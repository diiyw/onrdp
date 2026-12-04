package authenticator

import (
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func ReadQR(path string) (Token, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return Token{}, ErrInvalid
	}
	file, err := os.Open(path)
	if err != nil {
		return Token{}, ErrInvalid
	}
	defer file.Close()
	config, _, err := image.DecodeConfig(file)
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > (16<<20)/config.Height {
		return Token{}, ErrInvalid
	}
	if _, err := file.Seek(0, 0); err != nil {
		return Token{}, ErrInvalid
	}
	picture, _, err := image.Decode(file)
	if err != nil {
		return Token{}, ErrInvalid
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(picture)
	if err != nil {
		return Token{}, ErrInvalid
	}
	result, err := qrcode.NewQRCodeReader().Decode(bitmap, map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER: true,
	})
	if err != nil {
		return Token{}, ErrInvalid
	}
	return Parse(result.GetText())
}
