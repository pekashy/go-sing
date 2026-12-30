package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"

	"fyne.io/fyne/v2"
)

// greyed is icon without its colours, as the notification area shows it while the VPN is not connected. It is icon
// itself if that is not a PNG.
func greyed(icon fyne.Resource) fyne.Resource {
	picture, err := png.Decode(bytes.NewReader(icon.Content()))
	if err != nil {
		return icon
	}
	bounds := picture.Bounds()
	grey := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pixel := color.NRGBAModel.Convert(picture.At(x, y)).(color.NRGBA)
			// The brightness that the eye sees in the colour, by the weights of ITU-R BT.601.
			level := uint8((299*uint32(pixel.R) + 587*uint32(pixel.G) + 114*uint32(pixel.B) + 500) / 1000)
			grey.SetNRGBA(x, y, color.NRGBA{R: level, G: level, B: level, A: pixel.A})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, grey); err != nil {
		return icon
	}
	return fyne.NewStaticResource("Icon-not-connected.png", encoded.Bytes())
}
