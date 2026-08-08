package service

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	stdDraw "image/draw"
	_ "image/jpeg"
	"image/png"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	novelAIMaxInputImageBytes  = 10 << 20
	novelAIMaxInputImageEdge   = 8192
	novelAIMaxInputImagePixels = 16 * 1024 * 1024
)

type novelAIInputImage struct {
	Data   []byte
	MIME   string
	Width  int
	Height int
}

type novelAIInpaintContext struct {
	source        *image.RGBA
	compositeMask *image.Gray
}

func decodeNovelAIInputImage(value, field string) (*novelAIInputImage, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%s is required", field)
	}

	declaredMIME := ""
	encoded := value
	if strings.HasPrefix(strings.ToLower(value), "data:") {
		comma := strings.IndexByte(value, ',')
		if comma <= len("data:") {
			return nil, fmt.Errorf("%s must be a base64 image data URL", field)
		}
		header := value[len("data:"):comma]
		parts := strings.Split(header, ";")
		declaredMIME = strings.ToLower(strings.TrimSpace(parts[0]))
		if len(parts) != 2 || !strings.EqualFold(strings.TrimSpace(parts[1]), "base64") {
			return nil, fmt.Errorf("%s must be a base64 image data URL", field)
		}
		encoded = strings.TrimSpace(value[comma+1:])
	}
	if strings.IndexFunc(encoded, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) >= 0 {
		return nil, fmt.Errorf("%s contains invalid base64 whitespace", field)
	}
	if base64.StdEncoding.DecodedLen(len(encoded)) > novelAIMaxInputImageBytes {
		return nil, fmt.Errorf("%s exceeds the %d byte limit", field, novelAIMaxInputImageBytes)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("%s contains invalid base64 image data", field)
	}
	if len(data) > novelAIMaxInputImageBytes {
		return nil, fmt.Errorf("%s exceeds the %d byte limit", field, novelAIMaxInputImageBytes)
	}

	mime := httpImageMIME(data)
	if mime == "" {
		return nil, fmt.Errorf("%s must be a PNG, JPEG, or WebP image", field)
	}
	if declaredMIME != "" && normalizeNovelAIImageMIME(declaredMIME) != mime {
		return nil, fmt.Errorf("%s data URL type does not match the image", field)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nil, fmt.Errorf("%s contains an invalid image", field)
	}
	if config.Width > novelAIMaxInputImageEdge || config.Height > novelAIMaxInputImageEdge {
		return nil, fmt.Errorf("%s dimensions must not exceed %d pixels per side", field, novelAIMaxInputImageEdge)
	}
	if int64(config.Width)*int64(config.Height) > novelAIMaxInputImagePixels {
		return nil, fmt.Errorf("%s exceeds the %d pixel limit", field, novelAIMaxInputImagePixels)
	}
	return &novelAIInputImage{Data: data, MIME: mime, Width: config.Width, Height: config.Height}, nil
}

func httpImageMIME(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

func normalizeNovelAIImageMIME(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "image/png":
		return "image/png"
	case "image/jpeg", "image/jpg":
		return "image/jpeg"
	case "image/webp":
		return "image/webp"
	default:
		return ""
	}
}

func normalizeNovelAISourceImage(input *novelAIInputImage, width, height int) (string, error) {
	canvas, err := normalizeNovelAISourceCanvas(input, width, height)
	if err != nil {
		return "", err
	}
	return encodeNovelAIPNG(canvas)
}

func normalizeNovelAIPreciseReference(input *novelAIInputImage) (string, error) {
	if input == nil || input.Width <= 0 || input.Height <= 0 {
		return "", errors.New("NovelAI precise reference image is required")
	}
	candidates := [][2]int{{1024, 1536}, {1536, 1024}, {1472, 1472}}
	ratio := float64(input.Width) / float64(input.Height)
	selected := candidates[0]
	selectedDistance := absFloat(float64(selected[0])/float64(selected[1]) - ratio)
	for _, candidate := range candidates[1:] {
		distance := absFloat(float64(candidate[0])/float64(candidate[1]) - ratio)
		if distance < selectedDistance {
			selected = candidate
			selectedDistance = distance
		}
	}
	return normalizeNovelAIImageToCanvas(input, selected[0], selected[1], color.RGBA{A: 255})
}

func prepareNovelAIInpaintInputs(sourceInput, maskInput *novelAIInputImage, width, height int) (string, string, *novelAIInpaintContext, error) {
	source, err := normalizeNovelAISourceCanvas(sourceInput, width, height)
	if err != nil {
		return "", "", nil, err
	}
	imageBase64, err := encodeNovelAIPNG(source)
	if err != nil {
		return "", "", nil, err
	}
	maskBase64, compositeMask, err := normalizeNovelAIMask(maskInput, width, height)
	if err != nil {
		return "", "", nil, err
	}
	return imageBase64, maskBase64, &novelAIInpaintContext{source: source, compositeMask: compositeMask}, nil
}

func normalizeNovelAIMask(input *novelAIInputImage, width, height int) (string, *image.Gray, error) {
	decoded, err := decodeNovelAIImage(input)
	if err != nil {
		return "", nil, err
	}

	latentWidth := width / 8
	latentHeight := height / 8
	if latentWidth <= 0 || latentHeight <= 0 {
		return "", nil, errors.New("NovelAI mask dimensions are invalid")
	}
	resized := image.NewRGBA(image.Rect(0, 0, latentWidth, latentHeight))
	xdraw.NearestNeighbor.Scale(resized, resized.Bounds(), decoded, decoded.Bounds(), xdraw.Src, nil)
	latentMask := image.NewGray(resized.Bounds())
	for y := 0; y < latentHeight; y++ {
		for x := 0; x < latentWidth; x++ {
			r, g, b, _ := resized.At(x, y).RGBA()
			value := maxUint32(r, g, b)
			if uint8(value>>8) > 155 {
				latentMask.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}

	// The official web client downsamples and thresholds the editable mask, then
	// expands it back to the requested canvas before sending it upstream.
	upstreamMask := image.NewGray(image.Rect(0, 0, width, height))
	xdraw.NearestNeighbor.Scale(upstreamMask, upstreamMask.Bounds(), latentMask, latentMask.Bounds(), xdraw.Src, nil)
	maskBase64, err := encodeNovelAIPNG(upstreamMask)
	if err != nil {
		return "", nil, err
	}

	// NovelAI returns generated pixels outside the requested region as well. The
	// web client restores the source image with a dilated and feathered mask.
	dilated := dilateNovelAIGrayMask(latentMask, 4)
	compositeMask := image.NewGray(image.Rect(0, 0, width, height))
	xdraw.NearestNeighbor.Scale(compositeMask, compositeMask.Bounds(), dilated, dilated.Bounds(), xdraw.Src, nil)
	compositeMask = boxBlurNovelAIGrayMask(compositeMask, 20, 2)
	return maskBase64, compositeMask, nil
}

func normalizeNovelAISourceCanvas(input *novelAIInputImage, width, height int) (*image.RGBA, error) {
	decoded, err := decodeNovelAIImage(input)
	if err != nil {
		return nil, err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	stdDraw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, stdDraw.Src)
	xdraw.CatmullRom.Scale(canvas, canvas.Bounds(), decoded, decoded.Bounds(), xdraw.Over, nil)
	return canvas, nil
}

func dilateNovelAIGrayMask(input *image.Gray, radius int) *image.Gray {
	if input == nil || radius <= 0 {
		return input
	}
	output := image.NewGray(input.Bounds())
	bounds := input.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if input.GrayAt(x, y).Y == 0 {
				continue
			}
			for targetY := maxNovelAIInt(bounds.Min.Y, y-radius); targetY <= minNovelAIInt(bounds.Max.Y-1, y+radius); targetY++ {
				for targetX := maxNovelAIInt(bounds.Min.X, x-radius); targetX <= minNovelAIInt(bounds.Max.X-1, x+radius); targetX++ {
					output.SetGray(targetX, targetY, color.Gray{Y: 255})
				}
			}
		}
	}
	return output
}

func boxBlurNovelAIGrayMask(input *image.Gray, radius, iterations int) *image.Gray {
	if input == nil || radius <= 0 || iterations <= 0 {
		return input
	}
	current := input
	for iteration := 0; iteration < iterations; iteration++ {
		bounds := current.Bounds()
		horizontal := image.NewGray(bounds)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			sum := 0
			for x := bounds.Min.X; x <= minNovelAIInt(bounds.Max.X-1, bounds.Min.X+radius); x++ {
				sum += int(current.GrayAt(x, y).Y)
			}
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				left := maxNovelAIInt(bounds.Min.X, x-radius)
				right := minNovelAIInt(bounds.Max.X-1, x+radius)
				horizontal.SetGray(x, y, color.Gray{Y: uint8(sum / (right - left + 1))})
				removeX := x - radius
				if removeX >= bounds.Min.X {
					sum -= int(current.GrayAt(removeX, y).Y)
				}
				addX := x + radius + 1
				if addX < bounds.Max.X {
					sum += int(current.GrayAt(addX, y).Y)
				}
			}
		}

		vertical := image.NewGray(bounds)
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			sum := 0
			for y := bounds.Min.Y; y <= minNovelAIInt(bounds.Max.Y-1, bounds.Min.Y+radius); y++ {
				sum += int(horizontal.GrayAt(x, y).Y)
			}
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				top := maxNovelAIInt(bounds.Min.Y, y-radius)
				bottom := minNovelAIInt(bounds.Max.Y-1, y+radius)
				vertical.SetGray(x, y, color.Gray{Y: uint8(sum / (bottom - top + 1))})
				removeY := y - radius
				if removeY >= bounds.Min.Y {
					sum -= int(horizontal.GrayAt(x, removeY).Y)
				}
				addY := y + radius + 1
				if addY < bounds.Max.Y {
					sum += int(horizontal.GrayAt(x, addY).Y)
				}
			}
		}
		current = vertical
	}
	return current
}

func compositeNovelAIInpaintImage(generatedData []byte, context *novelAIInpaintContext) ([]byte, error) {
	if context == nil || context.source == nil || context.compositeMask == nil {
		return generatedData, nil
	}
	generated, _, err := image.Decode(bytes.NewReader(generatedData))
	if err != nil {
		return nil, errors.New("NovelAI inpaint result could not be decoded")
	}
	bounds := context.source.Bounds()
	if generated.Bounds().Dx() != bounds.Dx() || generated.Bounds().Dy() != bounds.Dy() {
		return nil, fmt.Errorf("NovelAI inpaint result dimensions %dx%d do not match requested %dx%d", generated.Bounds().Dx(), generated.Bounds().Dy(), bounds.Dx(), bounds.Dy())
	}
	output := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			generatedColor := color.NRGBAModel.Convert(generated.At(
				generated.Bounds().Min.X+x-bounds.Min.X,
				generated.Bounds().Min.Y+y-bounds.Min.Y,
			)).(color.NRGBA)
			sourceColor := color.NRGBAModel.Convert(context.source.At(x, y)).(color.NRGBA)
			weight := int(context.compositeMask.GrayAt(x, y).Y)
			inverse := 255 - weight
			output.SetNRGBA(x, y, color.NRGBA{
				R: uint8((int(generatedColor.R)*weight + int(sourceColor.R)*inverse + 127) / 255),
				G: uint8((int(generatedColor.G)*weight + int(sourceColor.G)*inverse + 127) / 255),
				B: uint8((int(generatedColor.B)*weight + int(sourceColor.B)*inverse + 127) / 255),
				A: uint8((int(generatedColor.A)*weight + int(sourceColor.A)*inverse + 127) / 255),
			})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, output); err != nil {
		return nil, fmt.Errorf("encode composited NovelAI inpaint image: %w", err)
	}
	return encoded.Bytes(), nil
}

func normalizeNovelAIImageToCanvas(input *novelAIInputImage, width, height int, background color.Color) (string, error) {
	decoded, err := decodeNovelAIImage(input)
	if err != nil {
		return "", err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	stdDraw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: background}, image.Point{}, stdDraw.Src)
	destination := containedImageRectangle(decoded.Bounds().Dx(), decoded.Bounds().Dy(), width, height)
	xdraw.CatmullRom.Scale(canvas, destination, decoded, decoded.Bounds(), xdraw.Over, nil)
	return encodeNovelAIPNG(canvas)
}

func decodeNovelAIImage(input *novelAIInputImage) (image.Image, error) {
	if input == nil || len(input.Data) == 0 {
		return nil, errors.New("NovelAI input image is required")
	}
	decoded, _, err := image.Decode(bytes.NewReader(input.Data))
	if err != nil {
		return nil, errors.New("NovelAI input image could not be decoded")
	}
	return decoded, nil
}

func containedImageRectangle(sourceWidth, sourceHeight, targetWidth, targetHeight int) image.Rectangle {
	if sourceWidth <= 0 || sourceHeight <= 0 || targetWidth <= 0 || targetHeight <= 0 {
		return image.Rectangle{}
	}
	scale := minFloat(float64(targetWidth)/float64(sourceWidth), float64(targetHeight)/float64(sourceHeight))
	width := maxNovelAIInt(1, int(float64(sourceWidth)*scale+0.5))
	height := maxNovelAIInt(1, int(float64(sourceHeight)*scale+0.5))
	left := (targetWidth - width) / 2
	top := (targetHeight - height) / 2
	return image.Rect(left, top, left+width, top+height)
}

func encodeNovelAIPNG(input image.Image) (string, error) {
	var output bytes.Buffer
	if err := png.Encode(&output, input); err != nil {
		return "", fmt.Errorf("encode NovelAI PNG: %w", err)
	}
	return base64.StdEncoding.EncodeToString(output.Bytes()), nil
}

func absFloat(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func minFloat(left, right float64) float64 {
	if left < right {
		return left
	}
	return right
}

func maxNovelAIInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func minNovelAIInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func maxUint32(values ...uint32) uint32 {
	var maximum uint32
	for _, value := range values {
		if value > maximum {
			maximum = value
		}
	}
	return maximum
}
