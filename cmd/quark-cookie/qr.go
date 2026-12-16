package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	// 与原 Python 版本 qrcode.QRCode(border=2, box_size=10) 保持一致。
	qrBorder = 2
	qrBox    = 10
)

func makeQR(content string) (*qrcode.QRCode, error) {
	qr, err := qrcode.New(content, qrcode.Low)
	if err != nil {
		return nil, err
	}
	// 库默认带 4 模块静区；这里关闭，改为自己加 2 模块静区。
	qr.DisableBorder = true
	return qr, nil
}

// qrMatrix 返回包含静区的模块矩阵，true 表示深色模块。
func qrMatrix(qr *qrcode.QRCode, border int) [][]bool {
	bitmap := qr.Bitmap()
	size := len(bitmap) + 2*border
	matrix := make([][]bool, size)
	for i := range matrix {
		matrix[i] = make([]bool, size)
	}
	for y := 0; y < len(bitmap); y++ {
		for x := 0; x < len(bitmap[y]); x++ {
			matrix[y+border][x+border] = bitmap[y][x]
		}
	}
	return matrix
}

// renderASCII 用半块字符把二维码画到终端；深色模块显示为亮色块，
// 适合深色背景终端（对应 Python 的 print_ascii(invert=True)）。
func renderASCII(matrix [][]bool) string {
	var builder strings.Builder
	for y := 0; y < len(matrix); y += 2 {
		top := matrix[y]
		var bottom []bool
		if y+1 < len(matrix) {
			bottom = matrix[y+1]
		}
		for x := range top {
			topDark := top[x]
			bottomDark := false
			if bottom != nil {
				bottomDark = bottom[x]
			}
			switch {
			case topDark && bottomDark:
				builder.WriteString("█")
			case topDark && !bottomDark:
				builder.WriteString("▀")
			case !topDark && bottomDark:
				builder.WriteString("▄")
			default:
				builder.WriteString(" ")
			}
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func qrPNG(matrix [][]bool, boxSize int) ([]byte, error) {
	modules := len(matrix)
	size := modules * boxSize
	palette := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, size, size), palette)
	for i := range img.Pix {
		img.Pix[i] = 1 // 白色背景
	}
	for y, row := range matrix {
		for x, dark := range row {
			if !dark {
				continue
			}
			for dy := 0; dy < boxSize; dy++ {
				start := (y*boxSize+dy)*img.Stride + x*boxSize
				for dx := 0; dx < boxSize; dx++ {
					img.Pix[start+dx] = 0 // 黑色模块
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// saveQRImage 保存二维码 PNG，失败时打印警告并返回 false（仍可继续等待扫码）。
func saveQRImage(matrix [][]bool, content, path string) bool {
	err := func() error {
		data, err := qrPNG(matrix, qrBox)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		fd, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		if _, err := fd.Write(data); err != nil {
			_ = fd.Close()
			return err
		}
		return fd.Close()
	}()
	if err != nil {
		eprint(fmt.Sprintf("警告：保存二维码图片失败：%v", err))
		eprint("二维码内容：" + content)
		return false
	}
	_ = os.Chmod(path, 0o600)
	return true
}
