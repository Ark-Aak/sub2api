package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

var novelAITestPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func makeNovelAIInputPNG(t *testing.T, width, height int, fill color.Color) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			canvas.Set(x, y, fill)
		}
	}
	var output bytes.Buffer
	require.NoError(t, png.Encode(&output, canvas))
	return output.Bytes()
}

func makeNovelAISplitMaskPNG(t *testing.T, width, height, splitX int) []byte {
	t.Helper()
	canvas := image.NewGray(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := splitX; x < width; x++ {
			canvas.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	var output bytes.Buffer
	require.NoError(t, png.Encode(&output, canvas))
	return output.Bytes()
}

func novelAITestDataURL(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

type novelAIHTTPUpstreamStub struct {
	do func(*http.Request) (*http.Response, error)
}

func (s *novelAIHTTPUpstreamStub) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return s.do(req)
}

func (s *novelAIHTTPUpstreamStub) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return s.do(req)
}

type novelAIAccountRepoStub struct {
	AccountRepository
	account      *Account
	errorMessage string
	rateLimited  time.Time
	extra        map[string]any
	clearCount   int
}

func (s *novelAIAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	if s.account == nil || s.account.ID != id {
		return nil, ErrAccountNotFound
	}
	return s.account, nil
}

func (s *novelAIAccountRepoStub) SetError(_ context.Context, _ int64, message string) error {
	s.errorMessage = message
	return nil
}

func (s *novelAIAccountRepoStub) SetRateLimited(_ context.Context, _ int64, until time.Time) error {
	s.rateLimited = until
	return nil
}

func (s *novelAIAccountRepoStub) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	s.extra = updates
	return nil
}

func (s *novelAIAccountRepoStub) ClearError(_ context.Context, _ int64) error {
	s.clearCount++
	return nil
}

func newNovelAITestGinContext(method, path, contentType string, body []byte) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		c.Request.Header.Set("Content-Type", contentType)
	}
	return c, recorder
}

func makeNovelAITestZIP(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for name, data := range entries {
		entry, err := writer.Create(name)
		require.NoError(t, err)
		_, err = entry.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return body.Bytes()
}

func decodeNovelAIRequestBody(t *testing.T, body []byte, contentType string) map[string]any {
	t.Helper()
	require.Equal(t, "application/json", contentType)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	return payload
}

func TestParseNovelAIImagesRequestDefaults(t *testing.T) {
	body := []byte(`{"prompt":"1girl, outdoors"}`)
	c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)

	parsed, err := (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
	require.NoError(t, err)
	require.Equal(t, novelAIDefaultModel, parsed.Model)
	require.Equal(t, "832x1216", parsed.Size)
	require.Equal(t, 1, parsed.N)
	require.Equal(t, OpenAIImagesCapabilityNative, parsed.RequiredCapability)
}

func TestParseNovelAIImagesRequestAcceptsConfiguredMaximumPixels(t *testing.T) {
	body := []byte(`{"prompt":"wide scene","size":"2048x1536"}`)
	c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)

	parsed, err := (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
	require.NoError(t, err)
	require.Equal(t, "2048x1536", parsed.Size)
}

func TestParseNovelAIInfillDerivesSizeFromSourceImage(t *testing.T) {
	imageData := novelAITestDataURL(makeNovelAIInputPNG(t, 1216, 832, color.White))
	maskData := novelAITestDataURL(makeNovelAIInputPNG(t, 1216, 832, color.Black))
	body, err := json.Marshal(map[string]any{
		"model": "nai-diffusion-4-5-full", "prompt": "replace sky", "size": "64x64",
		"novelai": map[string]any{"action": "infill", "image": imageData, "mask": maskData},
	})
	require.NoError(t, err)
	c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)

	parsed, err := (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
	require.NoError(t, err)
	require.Equal(t, "1216x832", parsed.Size)
}

func TestParseNovelAIInfillRejectsUnsupportedExactSourceSize(t *testing.T) {
	imageData := novelAITestDataURL(makeNovelAIInputPNG(t, 1000, 832, color.White))
	maskData := novelAITestDataURL(makeNovelAIInputPNG(t, 1000, 832, color.Black))
	body, err := json.Marshal(map[string]any{
		"model": "nai-diffusion-4-5-full", "prompt": "replace sky", "size": "1024x832",
		"novelai": map[string]any{"action": "infill", "image": imageData, "mask": maskData},
	})
	require.NoError(t, err)
	c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)

	_, err = (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
	require.ErrorContains(t, err, "multiples of 64")
}

func TestParseNovelAIImagesRequestRejectsInvalidRESTFields(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		message string
	}{
		{name: "fractional n", body: `{"prompt":"x","n":1.5}`, message: "n must be an integer"},
		{name: "too many", body: `{"prompt":"x","n":9}`, message: "n must be between"},
		{name: "unknown extension", body: `{"prompt":"x","novelai":{"unknown":true}}`, message: "unknown field"},
		{name: "stream", body: `{"prompt":"x","stream":true}`, message: "streaming"},
		{name: "OpenAI quality", body: `{"prompt":"x","quality":"high"}`, message: "OpenAI-specific"},
		{name: "response URL", body: `{"prompt":"x","response_format":"url"}`, message: "b64_json"},
		{name: "bad dimensions", body: `{"prompt":"x","size":"800x800"}`, message: "multiples of 64"},
		{name: "too many pixels", body: `{"prompt":"x","size":"2048x2048"}`, message: "pixel limit"},
		{name: "edge too long", body: `{"prompt":"x","size":"64x2112"}`, message: "must not exceed 2048"},
		{name: "conflicting negative prompts", body: `{"prompt":"x","novelai":{"undesired_content":"a","negative_prompt":"b"}}`, message: "only one"},
		{name: "dynamic SMEA without SMEA", body: `{"prompt":"x","novelai":{"smea_dyn":true}}`, message: "requires"},
		{name: "too many characters", body: `{"prompt":"x","novelai":{"characters":[{"gender":"girl"},{"gender":"girl"},{"gender":"girl"},{"gender":"girl"},{"gender":"girl"},{"gender":"girl"},{"gender":"girl"}]}}`, message: "at most 6"},
		{name: "bad character gender", body: `{"prompt":"x","novelai":{"characters":[{"gender":"female"}]}}`, message: "must be girl, boy, or other"},
		{name: "empty character", body: `{"prompt":"x","novelai":{"characters":[{"negative_prompt":"blurry"}]}}`, message: "requires gender or prompt"},
		{name: "bad character center", body: `{"prompt":"x","novelai":{"characters":[{"gender":"girl","center":{"x":1.2,"y":0.5}}]}}`, message: "coordinates must be between 0 and 1"},
		{name: "characters require V4", body: `{"model":"nai-diffusion-3","prompt":"x","novelai":{"characters":[{"gender":"girl"}]}}`, message: "only by NovelAI V4"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(test.body)
			c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)
			_, err := (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
			require.ErrorContains(t, err, test.message)
		})
	}
}

func TestParseNovelAIImageInputsAndModerationBody(t *testing.T) {
	imageData := novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.White))
	maskData := novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.Black))
	referenceData := novelAITestDataURL(makeNovelAIInputPNG(t, 80, 64, color.RGBA{R: 10, G: 20, B: 30, A: 255}))
	body, err := json.Marshal(map[string]any{
		"model":  "nai-diffusion-4-5-full",
		"prompt": "replace the sky",
		"size":   "64x64",
		"novelai": map[string]any{
			"action": "infill",
			"image":  imageData,
			"mask":   maskData,
			"references": []any{map[string]any{
				"image": referenceData, "description": "style", "strength": 0.75, "fidelity": 0.8,
			}},
		},
	})
	require.NoError(t, err)
	c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)
	parsed, err := (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
	require.NoError(t, err)
	require.Equal(t, novelAIActionInfill, parsed.NovelAI.Action)
	require.NotNil(t, parsed.NovelAI.validatedImage)
	require.NotNil(t, parsed.NovelAI.validatedMask)
	require.Len(t, parsed.NovelAI.validatedReferences, 1)

	var moderation struct {
		Prompt string              `json:"prompt"`
		Images []map[string]string `json:"images"`
	}
	require.NoError(t, json.Unmarshal(parsed.ModerationBody(), &moderation))
	require.Equal(t, "replace the sky", moderation.Prompt)
	require.Len(t, moderation.Images, 3)
	for _, item := range moderation.Images {
		require.Contains(t, item["image_url"], "data:image/png;base64,")
	}
}

func TestParseNovelAIImageInputsRejectsInvalidCombinations(t *testing.T) {
	image64 := novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.White))
	image128 := novelAITestDataURL(makeNovelAIInputPNG(t, 128, 64, color.White))
	tests := []struct {
		name    string
		model   string
		options map[string]any
		message string
	}{
		{name: "img2img requires image", options: map[string]any{"action": "img2img"}, message: "novelai.image is required"},
		{name: "infill requires mask", options: map[string]any{"action": "infill", "image": image64}, message: "novelai.mask is required"},
		{name: "mask dimensions", options: map[string]any{"action": "infill", "image": image64, "mask": image128}, message: "dimensions must match"},
		{name: "removed add original option", options: map[string]any{"action": "infill", "image": image64, "mask": image64, "add_original_image": true}, message: "unknown field"},
		{name: "reference V4.5 only", model: "nai-diffusion-4-full", options: map[string]any{"references": []any{map[string]any{"image": image64}}}, message: "only by NovelAI V4.5"},
		{name: "reference description", options: map[string]any{"references": []any{map[string]any{"image": image64, "description": "costume"}}}, message: "description must be"},
		{name: "reference range", options: map[string]any{"references": []any{map[string]any{"image": image64, "strength": 1.1}}}, message: "strength must be"},
		{name: "unknown reference field", options: map[string]any{"references": []any{map[string]any{"image": image64, "unknown": true}}}, message: "unknown field"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			model := test.model
			if model == "" {
				model = "nai-diffusion-4-5-full"
			}
			body, err := json.Marshal(map[string]any{"model": model, "prompt": "x", "size": "64x64", "novelai": test.options})
			require.NoError(t, err)
			c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", body)
			_, err = (&OpenAIGatewayService{}).ParseImagesRequestForPlatform(c, body, PlatformNovelAI)
			require.ErrorContains(t, err, test.message)
		})
	}
}

func TestBuildNovelAIImageRequestMapsNativeParameters(t *testing.T) {
	steps := 41
	seed := int64(1234)
	cfgScale := 6.5
	cfgRescale := 0.25
	smea := true
	smeaDyn := true
	qualityTags := false
	ucPreset := 2
	parsed := &OpenAIImagesRequest{
		Model:  "nai-diffusion-4-5-full",
		Prompt: "1girl, outdoors",
		N:      2,
		Size:   "832x1216",
		NovelAI: &NovelAIImageOptions{
			UndesiredContent: "lowres, blurry, text",
			Seed:             &seed,
			Steps:            &steps,
			Sampler:          "k_dpmpp_2m",
			CFGScale:         &cfgScale,
			CFGRescale:       &cfgRescale,
			NoiseSchedule:    "exponential",
			SMEA:             &smea,
			SMEADyn:          &smeaDyn,
			QualityTags:      &qualityTags,
			UCPreset:         &ucPreset,
			Characters: []NovelAICharacterPrompt{
				{
					Gender:         "girl",
					Prompt:         "purple hair, green eyes",
					NegativePrompt: "red hair",
					Center:         &NovelAICharacterCenter{X: 0.25, Y: 0.75},
				},
				{
					Gender:         "boy",
					Prompt:         "black jacket",
					NegativePrompt: "hat",
				},
			},
		},
	}

	body, contentType, anlasUsage, err := buildNovelAIImageRequest(parsed, parsed.Model)
	require.NoError(t, err)
	require.Equal(t, novelAIAnlasUsage{Width: 832, Height: 1216, Steps: 41, Samples: 2, SMEA: true, SMEADyn: true}, anlasUsage)
	payload := decodeNovelAIRequestBody(t, body, contentType)
	require.Equal(t, parsed.Model, payload["model"])
	require.Equal(t, parsed.Prompt, payload["input"])

	parameters := payload["parameters"].(map[string]any)
	require.Equal(t, "lowres, blurry, text", parameters["negative_prompt"])
	require.EqualValues(t, 2, parameters["n_samples"])
	require.EqualValues(t, 41, parameters["steps"])
	require.EqualValues(t, 1234, parameters["seed"])
	require.Equal(t, "k_dpmpp_2m", parameters["sampler"])
	require.Equal(t, "exponential", parameters["noise_schedule"])
	require.Equal(t, true, parameters["sm"])
	require.Equal(t, true, parameters["sm_dyn"])
	require.Equal(t, false, parameters["qualityToggle"])
	require.Equal(t, true, parameters["use_coords"])
	positivePrompt := parameters["v4_prompt"].(map[string]any)
	negativePrompt := parameters["v4_negative_prompt"].(map[string]any)
	require.Equal(t, "1girl, outdoors", positivePrompt["caption"].(map[string]any)["base_caption"])
	require.Equal(t, "lowres, blurry, text", negativePrompt["caption"].(map[string]any)["base_caption"])
	require.Equal(t, true, positivePrompt["use_coords"])
	require.Equal(t, true, positivePrompt["use_order"])
	require.Equal(t, false, negativePrompt["use_coords"])
	require.Equal(t, false, negativePrompt["use_order"])
	positiveCharacters := positivePrompt["caption"].(map[string]any)["char_captions"].([]any)
	negativeCharacters := negativePrompt["caption"].(map[string]any)["char_captions"].([]any)
	require.Len(t, positiveCharacters, 2)
	require.Len(t, negativeCharacters, 2)
	require.Equal(t, "girl, purple hair, green eyes", positiveCharacters[0].(map[string]any)["char_caption"])
	require.Equal(t, "red hair", negativeCharacters[0].(map[string]any)["char_caption"])
	require.Equal(t, "boy, black jacket", positiveCharacters[1].(map[string]any)["char_caption"])
	require.EqualValues(t, 0.25, positiveCharacters[0].(map[string]any)["centers"].([]any)[0].(map[string]any)["x"])
	require.EqualValues(t, 0.75, negativeCharacters[0].(map[string]any)["centers"].([]any)[0].(map[string]any)["y"])
}

func TestBuildNovelAIImageRequestMapsImg2Img(t *testing.T) {
	strength := 0.42
	noise := 0.15
	parsed := &OpenAIImagesRequest{
		Model: "nai-diffusion-4-5-full", Prompt: "variation", N: 1, Size: "64x64",
		NovelAI: &NovelAIImageOptions{
			Action: novelAIActionImg2Img, Image: novelAITestDataURL(makeNovelAIInputPNG(t, 96, 64, color.White)),
			Strength: &strength, Noise: &noise,
		},
	}
	body, contentType, usage, err := buildNovelAIImageRequest(parsed, parsed.Model)
	require.NoError(t, err)
	payload := decodeNovelAIRequestBody(t, body, contentType)
	require.Equal(t, novelAIActionImg2Img, payload["action"])
	require.Equal(t, parsed.Model, payload["model"])
	parameters := payload["parameters"].(map[string]any)
	require.EqualValues(t, strength, parameters["strength"])
	require.EqualValues(t, noise, parameters["noise"])
	require.Equal(t, false, parameters["color_correct"])
	require.NotEmpty(t, parameters["image"])
	require.False(t, parameters["sm"].(bool))
	require.True(t, usage.HasStrength)
	require.InDelta(t, strength, usage.Strength, 1e-12)
}

func TestBuildNovelAIImageRequestMapsInfillAndMask(t *testing.T) {
	inpaintStrength := 0.65
	source := novelAITestDataURL(makeNovelAIInputPNG(t, 128, 64, color.White))
	mask := novelAITestDataURL(makeNovelAIInputPNG(t, 128, 64, color.White))
	parsed := &OpenAIImagesRequest{
		Model: "nai-diffusion-4-5-full", Prompt: "repair", N: 1, Size: "128x64",
		NovelAI: &NovelAIImageOptions{
			Action: novelAIActionInfill, Image: source, Mask: mask, InpaintStrength: &inpaintStrength,
		},
	}
	body, contentType, usage, err := buildNovelAIImageRequest(parsed, parsed.Model)
	require.NoError(t, err)
	payload := decodeNovelAIRequestBody(t, body, contentType)
	require.Equal(t, novelAIActionInfill, payload["action"])
	require.Equal(t, "nai-diffusion-4-5-full-inpainting", payload["model"])
	require.Equal(t, "repair", payload["input"])
	parameters := payload["parameters"].(map[string]any)
	require.NotEmpty(t, parameters["image"])
	require.NotEmpty(t, parameters["mask"])
	require.Equal(t, false, parameters["add_original_image"])
	require.EqualValues(t, inpaintStrength, parameters["inpaintImg2ImgStrength"])
	require.EqualValues(t, inpaintStrength, parameters["img2img"].(map[string]any)["strength"])
	maskBytes, err := base64.StdEncoding.DecodeString(parameters["mask"].(string))
	require.NoError(t, err)
	config, format, err := image.DecodeConfig(bytes.NewReader(maskBytes))
	require.NoError(t, err)
	require.Equal(t, "png", format)
	require.Equal(t, 128, config.Width)
	require.Equal(t, 64, config.Height)
	require.Equal(t, "repair", parameters["v4_prompt"].(map[string]any)["caption"].(map[string]any)["base_caption"])
	decodedMask, err := png.Decode(bytes.NewReader(maskBytes))
	require.NoError(t, err)
	require.Equal(t, color.Gray{Y: 255}, color.GrayModel.Convert(decodedMask.At(0, 0)))
	require.True(t, usage.HasStrength)
}

func TestPrepareNovelAIInpaintUsesFullSizeBinaryMask(t *testing.T) {
	sourceInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.White)), "novelai.image")
	require.NoError(t, err)
	maskInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAISplitMaskPNG(t, 64, 64, 32)), "novelai.mask")
	require.NoError(t, err)

	_, maskBase64, prepared, err := prepareNovelAIInpaintInputs(sourceInput, maskInput, 128, 64)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	maskBytes, err := base64.StdEncoding.DecodeString(maskBase64)
	require.NoError(t, err)
	mask, err := png.Decode(bytes.NewReader(maskBytes))
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 128, 64), mask.Bounds())
	require.Equal(t, color.Gray{Y: 0}, color.GrayModel.Convert(mask.At(31, 32)))
	require.Equal(t, color.Gray{Y: 255}, color.GrayModel.Convert(mask.At(96, 32)))
	for y := 0; y < mask.Bounds().Dy(); y++ {
		for x := 0; x < mask.Bounds().Dx(); x++ {
			value := color.GrayModel.Convert(mask.At(x, y)).(color.Gray).Y
			require.Contains(t, []uint8{0, 255}, value)
		}
	}
}

func TestCompositeNovelAIInpaintRestoresUnmaskedPixels(t *testing.T) {
	sourceInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAIInputPNG(t, 256, 128, color.RGBA{R: 255, A: 255})), "novelai.image")
	require.NoError(t, err)
	maskInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAISplitMaskPNG(t, 256, 128, 128)), "novelai.mask")
	require.NoError(t, err)
	_, _, prepared, err := prepareNovelAIInpaintInputs(sourceInput, maskInput, 256, 128)
	require.NoError(t, err)

	generated := makeNovelAIInputPNG(t, 256, 128, color.RGBA{B: 255, A: 255})
	composited, err := compositeNovelAIInpaintImage(generated, prepared)
	require.NoError(t, err)
	result, err := png.Decode(bytes.NewReader(composited))
	require.NoError(t, err)
	require.Equal(t, color.NRGBA{R: 255, A: 255}, color.NRGBAModel.Convert(result.At(0, 64)))
	require.Equal(t, color.NRGBA{B: 255, A: 255}, color.NRGBAModel.Convert(result.At(255, 64)))
}

func TestCompositeNovelAIInpaintFullMaskKeepsGeneratedImage(t *testing.T) {
	sourceInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.RGBA{R: 255, A: 255})), "novelai.image")
	require.NoError(t, err)
	maskInput, err := decodeNovelAIInputImage(novelAITestDataURL(makeNovelAIInputPNG(t, 64, 64, color.White)), "novelai.mask")
	require.NoError(t, err)
	_, _, prepared, err := prepareNovelAIInpaintInputs(sourceInput, maskInput, 64, 64)
	require.NoError(t, err)

	generated := makeNovelAIInputPNG(t, 64, 64, color.RGBA{G: 255, A: 255})
	composited, err := compositeNovelAIInpaintImage(generated, prepared)
	require.NoError(t, err)
	result, err := png.Decode(bytes.NewReader(composited))
	require.NoError(t, err)
	require.Equal(t, color.NRGBA{G: 255, A: 255}, color.NRGBAModel.Convert(result.At(32, 32)))
}

func TestBuildNovelAIImageRequestMapsPreciseReferences(t *testing.T) {
	strength := 0.7
	fidelity := 0.8
	information := 0.9
	parsed := &OpenAIImagesRequest{
		Model: "nai-diffusion-4-5-full", Prompt: "character portrait", N: 2, Size: "64x64",
		NovelAI: &NovelAIImageOptions{References: []NovelAIPreciseReference{{
			Image: novelAITestDataURL(makeNovelAIInputPNG(t, 64, 96, color.White)), Description: "character",
			Strength: &strength, Fidelity: &fidelity, InformationExtracted: &information,
		}}},
	}
	body, contentType, usage, err := buildNovelAIImageRequest(parsed, parsed.Model)
	require.NoError(t, err)
	payload := decodeNovelAIRequestBody(t, body, contentType)
	parameters := payload["parameters"].(map[string]any)
	require.Len(t, parameters["director_reference_images"].([]any), 1)
	require.EqualValues(t, information, parameters["director_reference_information_extracted"].([]any)[0])
	require.EqualValues(t, strength, parameters["director_reference_strength_values"].([]any)[0])
	require.InDelta(t, 1-fidelity, parameters["director_reference_secondary_strength_values"].([]any)[0].(float64), 1e-12)
	description := parameters["director_reference_descriptions"].([]any)[0].(map[string]any)
	require.Equal(t, "character", description["caption"].(map[string]any)["base_caption"])
	require.Equal(t, 1, usage.ReferenceCount)
}

func TestExtractNovelAIImagesValidatesArchive(t *testing.T) {
	valid := makeNovelAITestZIP(t, map[string][]byte{
		"image-1.png":  novelAITestPNG,
		"image-2.webp": append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{0}, 8)...),
	})
	images, err := extractNovelAIImages(valid)
	require.NoError(t, err)
	require.Len(t, images, 2)

	unsafe := makeNovelAITestZIP(t, map[string][]byte{`..\image.png`: novelAITestPNG})
	_, err = extractNovelAIImages(unsafe)
	require.ErrorContains(t, err, "unsafe file name")

	nonImage := makeNovelAITestZIP(t, map[string][]byte{"image.png": []byte("not an image")})
	_, err = extractNovelAIImages(nonImage)
	require.ErrorContains(t, err, "not a valid PNG")

	tooMany := make(map[string][]byte, novelAIMaxImages+1)
	for i := 0; i <= novelAIMaxImages; i++ {
		tooMany[string(rune('a'+i))+".png"] = novelAITestPNG
	}
	_, err = extractNovelAIImages(makeNovelAITestZIP(t, tooMany))
	require.ErrorContains(t, err, "more than 8 files")
}

func TestForwardNovelAIImagesReturnsOpenAIResponseAndActualCount(t *testing.T) {
	zipBody := makeNovelAITestZIP(t, map[string][]byte{
		"one.png": novelAITestPNG,
		"two.png": novelAITestPNG,
	})
	upstream := &novelAIHTTPUpstreamStub{do: func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "/ai/generate-image", req.URL.Path)
		require.Equal(t, "Bearer persistent-token", req.Header.Get("Authorization"))
		require.Equal(t, "application/zip", req.Header.Get("Accept"))
		requestBody, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		payload := decodeNovelAIRequestBody(t, requestBody, req.Header.Get("Content-Type"))
		require.Equal(t, "generate", payload["action"])
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"X-Request-Id": []string{"nai-request"}},
			Body:       io.NopCloser(bytes.NewReader(zipBody)),
			Request:    req,
		}, nil
	}}
	svc := &OpenAIGatewayService{
		httpUpstream: upstream,
		cfg: &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
			AllowInsecureHTTP: true,
		}}},
	}
	account := &Account{
		ID:          7,
		Platform:    PlatformNovelAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "persistent-token", "base_url": "http://novelai.mock"},
	}
	parsed := &OpenAIImagesRequest{Model: novelAIDefaultModel, Prompt: "test", N: 2, Size: "832x1216"}
	c, recorder := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", nil)

	result, err := svc.forwardNovelAIImages(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.Equal(t, 2, result.ImageCount)
	require.Equal(t, novelAIDefaultModel, result.BillingModel)
	require.NotNil(t, result.NovelAIAnlas)
	require.Equal(t, 34, *result.NovelAIAnlas)
	require.Equal(t, ImageBillingSize1K, result.ImageSize)
	require.Equal(t, "nai-request", result.RequestID)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Data, 2)
	require.NotEmpty(t, response.Data[0].B64JSON)
}

func TestForwardNovelAIInpaintSendsFullMaskAndCompositesResult(t *testing.T) {
	source := makeNovelAIInputPNG(t, 256, 128, color.RGBA{R: 255, A: 255})
	mask := makeNovelAISplitMaskPNG(t, 256, 128, 128)
	generated := makeNovelAIInputPNG(t, 256, 128, color.RGBA{B: 255, A: 255})
	zipBody := makeNovelAITestZIP(t, map[string][]byte{"inpaint.png": generated})
	upstream := &novelAIHTTPUpstreamStub{do: func(req *http.Request) (*http.Response, error) {
		requestBody, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		payload := decodeNovelAIRequestBody(t, requestBody, req.Header.Get("Content-Type"))
		require.Equal(t, "replace the right side", payload["input"])
		parameters := payload["parameters"].(map[string]any)
		require.Equal(t, "replace the right side", parameters["v4_prompt"].(map[string]any)["caption"].(map[string]any)["base_caption"])
		maskBytes, err := base64.StdEncoding.DecodeString(parameters["mask"].(string))
		require.NoError(t, err)
		maskConfig, _, err := image.DecodeConfig(bytes.NewReader(maskBytes))
		require.NoError(t, err)
		require.Equal(t, 256, maskConfig.Width)
		require.Equal(t, 128, maskConfig.Height)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(zipBody)),
			Request:    req,
		}, nil
	}}
	svc := &OpenAIGatewayService{
		httpUpstream: upstream,
		cfg: &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
			AllowInsecureHTTP: true,
		}}},
	}
	account := &Account{
		ID:          8,
		Platform:    PlatformNovelAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "persistent-token", "base_url": "http://novelai.mock"},
	}
	parsed := &OpenAIImagesRequest{
		Model: novelAIDefaultModel, Prompt: "replace the right side", N: 1, Size: "256x128",
		NovelAI: &NovelAIImageOptions{
			Action: novelAIActionInfill,
			Image:  novelAITestDataURL(source),
			Mask:   novelAITestDataURL(mask),
		},
	}
	c, recorder := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", nil)

	result, err := svc.forwardNovelAIImages(context.Background(), c, account, parsed, "")
	require.NoError(t, err)
	require.Equal(t, 1, result.ImageCount)
	var response struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Data, 1)
	imageBytes, err := base64.StdEncoding.DecodeString(response.Data[0].B64JSON)
	require.NoError(t, err)
	composited, err := png.Decode(bytes.NewReader(imageBytes))
	require.NoError(t, err)
	require.Equal(t, color.NRGBA{R: 255, A: 255}, color.NRGBAModel.Convert(composited.At(0, 64)))
	require.Equal(t, color.NRGBA{B: 255, A: 255}, color.NRGBAModel.Convert(composited.At(255, 64)))
}

func TestNovelAIUpstreamErrorPolicies(t *testing.T) {
	tests := []struct {
		status       int
		wantError    bool
		wantCooldown bool
	}{
		{status: http.StatusUnauthorized, wantError: true},
		{status: http.StatusForbidden, wantError: true},
		{status: http.StatusPaymentRequired, wantCooldown: true},
		{status: http.StatusTooManyRequests, wantCooldown: true},
		{status: http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			repo := &novelAIAccountRepoStub{}
			svc := &OpenAIGatewayService{accountRepo: repo}
			account := &Account{ID: 9, Name: "nai", Platform: PlatformNovelAI, Type: AccountTypeAPIKey}
			c, _ := newNovelAITestGinContext(http.MethodPost, "/v1/images/generations", "application/json", nil)
			req := httptest.NewRequest(http.MethodPost, "https://image.novelai.net/ai/generate-image", nil)
			resp := &http.Response{
				StatusCode: test.status,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"message":"upstream failure"}`)),
				Request:    req,
			}
			_, err := svc.handleNovelAIImageError(context.Background(), c, account, resp, novelAIDefaultModel)
			var failoverErr *UpstreamFailoverError
			require.True(t, errors.As(err, &failoverErr))
			require.Equal(t, test.status, failoverErr.StatusCode)
			require.Equal(t, test.wantError, repo.errorMessage != "")
			require.Equal(t, test.wantCooldown, !repo.rateLimited.IsZero())
		})
	}
}

func TestCalculateNovelAIAnlas(t *testing.T) {
	base := novelAIAnlasUsage{Width: 832, Height: 1216, Steps: 23, Samples: 1}
	require.Equal(t, 17, calculateNovelAIAnlas(base, false))

	twoImages := base
	twoImages.Samples = 2
	require.Equal(t, 34, calculateNovelAIAnlas(twoImages, false))

	smea := base
	smea.SMEA = true
	require.Equal(t, 21, calculateNovelAIAnlas(smea, false))

	dynamicSMEA := smea
	dynamicSMEA.SMEADyn = true
	require.Equal(t, 24, calculateNovelAIAnlas(dynamicSMEA, false))

	minimum := novelAIAnlasUsage{Width: 64, Height: 64, Steps: 1, Samples: 1}
	require.Equal(t, 2, calculateNovelAIAnlas(minimum, false))
	require.Equal(t, 0, calculateNovelAIAnlas(base, true))
	require.Equal(t, 17, calculateNovelAIAnlas(twoImages, true))

	tooManySteps := base
	tooManySteps.Steps = 29
	require.Greater(t, calculateNovelAIAnlas(tooManySteps, true), 0)
	tooLarge := base
	tooLarge.Width = 1024
	tooLarge.Height = 1088
	require.Greater(t, calculateNovelAIAnlas(tooLarge, true), 0)
	require.Equal(t, 0, calculateNovelAIAnlas(novelAIAnlasUsage{}, false))

	img2img := base
	img2img.HasStrength = true
	img2img.Strength = 0.5
	require.Equal(t, 9, calculateNovelAIAnlas(img2img, false))
	img2img.Strength = 0
	require.Equal(t, 2, calculateNovelAIAnlas(img2img, false))

	referenced := base
	referenced.ReferenceCount = 2
	require.Equal(t, 27, calculateNovelAIAnlas(referenced, false))
	require.Equal(t, 27, calculateNovelAIAnlas(referenced, true), "Precise Reference disables the Opus free sample and adds 5 Anlas per reference")
}

func TestEstimateNovelAIRequestAnlasMatchesSubscriptionRule(t *testing.T) {
	steps := 23
	parsed := &OpenAIImagesRequest{
		N:    1,
		Size: "832x1216",
		NovelAI: &NovelAIImageOptions{
			Steps: &steps,
		},
	}

	paid, err := estimateNovelAIRequestAnlas(parsed, false)
	require.NoError(t, err)
	require.Equal(t, 17, paid)

	opus, err := estimateNovelAIRequestAnlas(parsed, true)
	require.NoError(t, err)
	require.Equal(t, 0, opus)
}

func TestNovelAIImageBillingUsesAnlasFormula(t *testing.T) {
	billing := &BillingService{}
	cost := billing.CalculateNovelAIImageCost(17, 0.011, 0.025, 1.5)
	require.InDelta(t, 17*0.011+0.025, cost.TotalCost, 1e-12)
	require.InDelta(t, 17*0.011*1.5+0.025, cost.ActualCost, 1e-12)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)

	opusFree := billing.CalculateNovelAIImageCost(0, 0.011, 0.025, 3)
	require.InDelta(t, 0.025, opusFree.TotalCost, 1e-12)
	require.InDelta(t, 0.025, opusFree.ActualCost, 1e-12)
}

func TestNovelAIPlatformAndSubscriptionHelpers(t *testing.T) {
	require.Equal(t, PlatformNovelAI, normalizeOpenAICompatiblePlatform(PlatformNovelAI))
	account := &Account{
		Platform:    PlatformNovelAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": " token "},
	}
	require.True(t, account.IsOpenAICompatible())
	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	require.Equal(t, "token", account.GetNovelAIToken())
	require.Equal(t, novelAIDefaultBaseURL, account.GetNovelAIBaseURL())

	snapshot, err := decodeNovelAISubscriptionSnapshot([]byte(`{
		"tier":3,
		"expiresAt":1790000000,
		"trainingStepsLeft":{"fixedTrainingStepsLeft":10000,"purchasedTrainingSteps":250}
	}`))
	require.NoError(t, err)
	require.Equal(t, 3, snapshot.Tier)
	require.EqualValues(t, 1790000000, snapshot.ExpiresAt)
	require.EqualValues(t, 10000, snapshot.FixedTrainingStepsLeft)
	require.EqualValues(t, 250, snapshot.PurchasedTrainingSteps)

	now := time.Unix(1_780_000_000, 0)
	opus := &Account{Extra: map[string]any{
		"novelai_subscription_tier":       float64(3),
		"novelai_subscription_expires_at": int64(1_790_000_000),
	}}
	require.True(t, novelAIHasActiveOpusSubscription(opus, now))
	opus.Extra["novelai_subscription_expires_at"] = int64(1_790_000_000_000)
	require.True(t, novelAIHasActiveOpusSubscription(opus, now))
	opus.Extra["novelai_subscription_expires_at"] = int64(1_770_000_000)
	require.False(t, novelAIHasActiveOpusSubscription(opus, now))
	opus.Extra["novelai_subscription_tier"] = 2
	require.False(t, novelAIHasActiveOpusSubscription(opus, now))
}

func TestNovelAIAccountCredentialsRequireAPIKeyAndPreserveTokenOnEdit(t *testing.T) {
	existing := map[string]any{
		"api_key":  "persistent-token",
		"base_url": "https://image.novelai.net",
	}
	merged := MergePreservingSensitiveCreds(existing, map[string]any{
		"base_url": "https://novelai-proxy.example.com",
	})
	require.Equal(t, "persistent-token", merged["api_key"])
	require.Equal(t, "https://novelai-proxy.example.com", merged["base_url"])
	require.NoError(t, validateNovelAIAccountCredentials(PlatformNovelAI, AccountTypeAPIKey, merged))
	require.Error(t, validateNovelAIAccountCredentials(PlatformNovelAI, AccountTypeOAuth, merged))
	require.Error(t, validateNovelAIAccountCredentials(
		PlatformNovelAI,
		AccountTypeAPIKey,
		map[string]any{"api_key": ""},
	))
}

func TestNovelAIAccountSubscriptionProbeIsReadOnly(t *testing.T) {
	repo := &novelAIAccountRepoStub{}
	upstream := &novelAIHTTPUpstreamStub{do: func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "/user/subscription", req.URL.Path)
		require.Equal(t, "Bearer token", req.Header.Get("Authorization"))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{
				"tier":2,"expiresAt":1790000000,
				"trainingStepsLeft":{"fixedTrainingStepsLeft":80,"purchasedTrainingSteps":20}
			}`)),
			Request: req,
		}, nil
	}}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: upstream,
		cfg: &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
			AllowInsecureHTTP: true,
		}}},
	}
	account := &Account{
		ID:          11,
		Platform:    PlatformNovelAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "token", "base_url": "http://novelai.mock"},
	}
	c, recorder := newNovelAITestGinContext(http.MethodPost, "/test", "application/json", nil)
	require.NoError(t, svc.testNovelAIAccountConnection(c, account))
	require.EqualValues(t, 2, repo.extra["novelai_subscription_tier"])
	require.EqualValues(t, 80, repo.extra["novelai_fixed_anlas"])
	require.EqualValues(t, 20, repo.extra["novelai_purchased_anlas"])
	require.EqualValues(t, 100, repo.extra["novelai_total_anlas"])
	require.Equal(t, 1, repo.clearCount)
	require.Contains(t, recorder.Body.String(), "test_complete")
}

func TestRefreshNovelAISubscriptionLoadsImportedAccountAndPersistsSnapshot(t *testing.T) {
	account := &Account{
		ID:          12,
		Platform:    PlatformNovelAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "token", "base_url": "http://novelai.mock"},
	}
	repo := &novelAIAccountRepoStub{account: account}
	upstream := &novelAIHTTPUpstreamStub{do: func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "/user/subscription", req.URL.Path)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{
				"tier":3,"expiresAt":1790000000,
				"trainingStepsLeft":{"fixedTrainingStepsLeft":9000,"purchasedTrainingSteps":25}
			}`)),
			Request: req,
		}, nil
	}}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: upstream,
		cfg: &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
			AllowInsecureHTTP: true,
		}}},
	}

	snapshot, err := svc.RefreshNovelAISubscription(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, 3, snapshot.Tier)
	require.EqualValues(t, 1790000000, snapshot.ExpiresAt)
	require.EqualValues(t, 3, repo.extra["novelai_subscription_tier"])
	require.EqualValues(t, 9025, repo.extra["novelai_total_anlas"])
	require.Equal(t, 1, repo.clearCount)
}
