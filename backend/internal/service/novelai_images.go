package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	novelAIDefaultBaseURL       = "https://image.novelai.net"
	novelAIGenerateImagePath    = "/ai/generate-image"
	novelAIDefaultModel         = "nai-diffusion-4-5-full"
	novelAIDefaultWidth         = 832
	novelAIDefaultHeight        = 1216
	novelAIDefaultSteps         = 23
	novelAIMaxImages            = 8
	novelAIMaxCharacters        = 6
	novelAIMaxPreciseReferences = 5
	novelAIMaxTotalInputBytes   = 32 << 20
	novelAIMaxEdge              = 2048
	novelAIMaxPixels            = 2048 * 1536
	novelAIMaxZIPBytes          = 64 << 20
	novelAIMaxImageBytes        = 24 << 20
	novelAIMaxErrorBytes        = 1 << 20
	novelAIResponseFormatBase64 = "b64_json"
)

type novelAIAnlasUsage struct {
	Width          int
	Height         int
	Steps          int
	Samples        int
	SMEA           bool
	SMEADyn        bool
	Strength       float64
	HasStrength    bool
	ReferenceCount int
}

const (
	novelAIActionGenerate = "generate"
	novelAIActionImg2Img  = "img2img"
	novelAIActionInfill   = "infill"
)

var novelAIModelIDs = []string{
	"nai-diffusion-4-5-full",
	"nai-diffusion-4-5-curated",
	"nai-diffusion-4-full",
	"nai-diffusion-4-curated-preview",
	"nai-diffusion-3",
	"nai-diffusion-furry-3",
}

var novelAIModels = func() map[string]struct{} {
	models := make(map[string]struct{}, len(novelAIModelIDs))
	for _, model := range novelAIModelIDs {
		models[model] = struct{}{}
	}
	return models
}()

var novelAISamplers = map[string]struct{}{
	"k_euler":              {},
	"k_euler_ancestral":    {},
	"k_dpmpp_2s_ancestral": {},
	"k_dpmpp_2m":           {},
	"k_dpmpp_sde":          {},
	"ddim_v3":              {},
}

var novelAINoiseSchedules = map[string]struct{}{
	"native":          {},
	"karras":          {},
	"exponential":     {},
	"polyexponential": {},
}

func IsNovelAIImageModel(model string) bool {
	_, ok := novelAIModels[strings.ToLower(strings.TrimSpace(model))]
	return ok
}

func NovelAIModelIDs() []string {
	return append([]string(nil), novelAIModelIDs...)
}

func applyImagesDefaultsForPlatform(req *OpenAIImagesRequest, platform string) {
	if platform != PlatformNovelAI {
		applyOpenAIImagesDefaults(req)
		return
	}
	if req == nil {
		return
	}
	if req.N <= 0 {
		req.N = 1
	}
	if strings.TrimSpace(req.Model) == "" {
		req.Model = novelAIDefaultModel
	}
	if strings.TrimSpace(req.Size) == "" {
		req.Size = fmt.Sprintf("%dx%d", novelAIDefaultWidth, novelAIDefaultHeight)
	}
}

func validateImagesRequestForPlatform(req *OpenAIImagesRequest, platform string) error {
	if platform != PlatformNovelAI {
		return validateOpenAIImagesModel(req.Model)
	}
	if req == nil {
		return errors.New("image request is required")
	}
	if req.Multipart || req.IsEdits() {
		return errors.New("NovelAI image generation accepts JSON requests only")
	}
	if req.Stream {
		return errors.New("NovelAI streaming image generation is not supported")
	}
	if req.HasNativeOptions || req.HasMask || len(req.InputImageURLs) > 0 || len(req.Uploads) > 0 {
		return errors.New("OpenAI-specific image options are not supported by NovelAI; use the novelai object")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return errors.New("prompt is required")
	}
	if !IsNovelAIImageModel(req.Model) {
		return fmt.Errorf("unsupported NovelAI image model %q", req.Model)
	}
	if req.N < 1 || req.N > novelAIMaxImages {
		return fmt.Errorf("n must be between 1 and %d for NovelAI", novelAIMaxImages)
	}
	if format := strings.ToLower(strings.TrimSpace(req.ResponseFormat)); format != "" && format != novelAIResponseFormatBase64 {
		return errors.New("NovelAI supports response_format=b64_json only")
	}
	if err := validateNovelAIOptions(req.NovelAI, req.Model); err != nil {
		return err
	}
	if req.NovelAI != nil && req.NovelAI.Action == novelAIActionInfill && req.NovelAI.validatedImage != nil {
		req.Size = fmt.Sprintf("%dx%d", req.NovelAI.validatedImage.Width, req.NovelAI.validatedImage.Height)
	}
	width, height, err := parseNovelAIImageSize(req.Size)
	if err != nil {
		return err
	}
	if int64(width)*int64(height) > int64(novelAIMaxPixels) {
		return fmt.Errorf("NovelAI image size exceeds the %d pixel limit", novelAIMaxPixels)
	}
	return nil
}

func parseNovelAIImageSize(size string) (int, int, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(size)), "x")
	if len(parts) != 2 {
		return 0, 0, errors.New("NovelAI size must use WIDTHxHEIGHT")
	}
	width, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, 0, errors.New("NovelAI image width is invalid")
	}
	height, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, errors.New("NovelAI image height is invalid")
	}
	if width < 64 || height < 64 || width%64 != 0 || height%64 != 0 {
		return 0, 0, errors.New("NovelAI width and height must be multiples of 64 and at least 64")
	}
	if width > novelAIMaxEdge || height > novelAIMaxEdge {
		return 0, 0, fmt.Errorf("NovelAI width and height must not exceed %d", novelAIMaxEdge)
	}
	return width, height, nil
}

func validateNovelAIOptions(options *NovelAIImageOptions, model string) error {
	if options == nil {
		return nil
	}
	if strings.TrimSpace(options.UndesiredContent) != "" && strings.TrimSpace(options.NegativePrompt) != "" {
		return errors.New("use only one of novelai.undesired_content and novelai.negative_prompt")
	}
	action, err := normalizeNovelAIAction(options.Action)
	if err != nil {
		return err
	}
	options.Action = action
	if options.Strength != nil && (*options.Strength < 0 || *options.Strength > 1) {
		return errors.New("novelai.strength must be between 0 and 1")
	}
	if options.Noise != nil && (*options.Noise < 0 || *options.Noise > 1) {
		return errors.New("novelai.noise must be between 0 and 1")
	}
	if options.InpaintStrength != nil && (*options.InpaintStrength < 0 || *options.InpaintStrength > 1) {
		return errors.New("novelai.inpaint_img2img_strength must be between 0 and 1")
	}
	if action != novelAIActionImg2Img && (options.Strength != nil || options.Noise != nil) {
		return errors.New("novelai.strength and novelai.noise are supported only with action=img2img")
	}
	if action != novelAIActionInfill && options.InpaintStrength != nil {
		return errors.New("novelai.inpaint_img2img_strength is supported only with action=infill")
	}

	options.validatedImage = nil
	options.validatedMask = nil
	options.validatedReferences = nil
	options.preparedInpaint = nil
	totalInputBytes := 0
	switch action {
	case novelAIActionGenerate:
		if strings.TrimSpace(options.Image) != "" || strings.TrimSpace(options.Mask) != "" {
			return errors.New("novelai.image and novelai.mask are not accepted with action=generate")
		}
	case novelAIActionImg2Img:
		if strings.TrimSpace(options.Mask) != "" {
			return errors.New("novelai.mask is supported only with action=infill")
		}
		input, decodeErr := decodeNovelAIInputImage(options.Image, "novelai.image")
		if decodeErr != nil {
			return decodeErr
		}
		options.validatedImage = input
		totalInputBytes += len(input.Data)
	case novelAIActionInfill:
		input, decodeErr := decodeNovelAIInputImage(options.Image, "novelai.image")
		if decodeErr != nil {
			return decodeErr
		}
		mask, decodeErr := decodeNovelAIInputImage(options.Mask, "novelai.mask")
		if decodeErr != nil {
			return decodeErr
		}
		if input.Width != mask.Width || input.Height != mask.Height {
			return errors.New("novelai.mask dimensions must match novelai.image")
		}
		options.validatedImage = input
		options.validatedMask = mask
		totalInputBytes += len(input.Data) + len(mask.Data)
	}

	if len(options.References) > novelAIMaxPreciseReferences {
		return fmt.Errorf("novelai.references supports at most %d images", novelAIMaxPreciseReferences)
	}
	if len(options.References) > 0 && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "nai-diffusion-4-5-") {
		return errors.New("novelai.references is supported only by NovelAI V4.5 models")
	}
	for index, reference := range options.References {
		description := strings.ToLower(strings.TrimSpace(reference.Description))
		if description == "" {
			description = "character&style"
			options.References[index].Description = description
		}
		switch description {
		case "character", "style", "character&style":
		default:
			return fmt.Errorf("novelai.references[%d].description must be character, style, or character&style", index)
		}
		if reference.Strength != nil && (*reference.Strength < 0 || *reference.Strength > 1) {
			return fmt.Errorf("novelai.references[%d].strength must be between 0 and 1", index)
		}
		if reference.Fidelity != nil && (*reference.Fidelity < 0 || *reference.Fidelity > 1) {
			return fmt.Errorf("novelai.references[%d].fidelity must be between 0 and 1", index)
		}
		if reference.InformationExtracted != nil && (*reference.InformationExtracted < 0 || *reference.InformationExtracted > 1) {
			return fmt.Errorf("novelai.references[%d].information_extracted must be between 0 and 1", index)
		}
		input, decodeErr := decodeNovelAIInputImage(reference.Image, fmt.Sprintf("novelai.references[%d].image", index))
		if decodeErr != nil {
			return decodeErr
		}
		options.validatedReferences = append(options.validatedReferences, input)
		totalInputBytes += len(input.Data)
	}
	if totalInputBytes > novelAIMaxTotalInputBytes {
		return fmt.Errorf("NovelAI input images exceed the %d byte total limit", novelAIMaxTotalInputBytes)
	}
	if options.Seed != nil && (*options.Seed < 0 || *options.Seed > int64(^uint32(0))) {
		return errors.New("novelai.seed must be between 0 and 4294967295")
	}
	if options.Steps != nil && (*options.Steps < 1 || *options.Steps > 50) {
		return errors.New("novelai.steps must be between 1 and 50")
	}
	if sampler := strings.ToLower(strings.TrimSpace(options.Sampler)); sampler != "" {
		if _, ok := novelAISamplers[sampler]; !ok {
			return fmt.Errorf("unsupported novelai.sampler %q", options.Sampler)
		}
	}
	if options.CFGScale != nil && (*options.CFGScale < 0 || *options.CFGScale > 20) {
		return errors.New("novelai.cfg_scale must be between 0 and 20")
	}
	if options.CFGRescale != nil && (*options.CFGRescale < 0 || *options.CFGRescale > 1) {
		return errors.New("novelai.cfg_rescale must be between 0 and 1")
	}
	if schedule := strings.ToLower(strings.TrimSpace(options.NoiseSchedule)); schedule != "" {
		if _, ok := novelAINoiseSchedules[schedule]; !ok {
			return fmt.Errorf("unsupported novelai.noise_schedule %q", options.NoiseSchedule)
		}
	}
	if options.UCPreset != nil && (*options.UCPreset < 0 || *options.UCPreset > 4) {
		return errors.New("novelai.uc_preset must be between 0 and 4")
	}
	if options.SMEADyn != nil && *options.SMEADyn && (options.SMEA == nil || !*options.SMEA) {
		return errors.New("novelai.smea_dyn requires novelai.smea=true")
	}
	if len(options.Characters) > novelAIMaxCharacters {
		return fmt.Errorf("novelai.characters supports at most %d characters", novelAIMaxCharacters)
	}
	if len(options.Characters) > 0 && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "nai-diffusion-4") {
		return errors.New("novelai.characters is supported only by NovelAI V4 models")
	}
	for index, character := range options.Characters {
		gender := strings.ToLower(strings.TrimSpace(character.Gender))
		if gender != "" && gender != "girl" && gender != "boy" && gender != "other" {
			return fmt.Errorf("novelai.characters[%d].gender must be girl, boy, or other", index)
		}
		if gender == "" && strings.TrimSpace(character.Prompt) == "" {
			return fmt.Errorf("novelai.characters[%d] requires gender or prompt", index)
		}
		if character.Center != nil && (character.Center.X < 0 || character.Center.X > 1 || character.Center.Y < 0 || character.Center.Y > 1) {
			return fmt.Errorf("novelai.characters[%d].center coordinates must be between 0 and 1", index)
		}
	}
	return nil
}

func normalizeNovelAIAction(action string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", novelAIActionGenerate:
		return novelAIActionGenerate, nil
	case novelAIActionImg2Img:
		return novelAIActionImg2Img, nil
	case novelAIActionInfill:
		return novelAIActionInfill, nil
	default:
		return "", errors.New("novelai.action must be generate, img2img, or infill")
	}
}

func novelAIModelForAction(model, action string) string {
	if action != novelAIActionInfill {
		return model
	}
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "nai-diffusion-4-5-full":
		return "nai-diffusion-4-5-full-inpainting"
	case "nai-diffusion-4-5-curated":
		return "nai-diffusion-4-5-curated-inpainting"
	case "nai-diffusion-4-full":
		return "nai-diffusion-4-full-inpainting"
	case "nai-diffusion-4-curated-preview":
		return "nai-diffusion-4-curated-inpainting"
	case "nai-diffusion-3":
		return "nai-diffusion-3-inpainting"
	case "nai-diffusion-furry-3":
		return "nai-diffusion-furry-3-inpainting"
	default:
		return model
	}
}

func (s *OpenAIGatewayService) forwardNovelAIImages(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	start := time.Now()
	requestModel := strings.TrimSpace(parsed.Model)
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" {
		requestModel = mapped
	}
	upstreamModel := account.GetMappedModel(requestModel)
	if !IsNovelAIImageModel(upstreamModel) {
		return nil, fmt.Errorf("unsupported NovelAI image model %q", upstreamModel)
	}

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	payload, contentType, anlasUsage, err := buildNovelAIImageRequest(parsed, upstreamModel)
	if err != nil {
		return nil, err
	}
	baseURL, err := s.validateUpstreamBaseURL(account.GetNovelAIBaseURL())
	if err != nil {
		return nil, err
	}
	targetURL := strings.TrimRight(baseURL, "/") + novelAIGenerateImagePath
	upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	upstreamReq.Header.Set("Authorization", "Bearer "+token)
	upstreamReq.Header.Set("Content-Type", contentType)
	upstreamReq.Header.Set("Accept", "application/zip")
	upstreamReq.Header.Set("User-Agent", "sub2api-novelai/1")

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	upstreamStart := time.Now()
	resp, err := s.httpUpstream.Do(upstreamReq, proxyURL, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		return nil, fmt.Errorf("NovelAI upstream request failed: %s", sanitizeUpstreamErrorMessage(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= http.StatusBadRequest {
		return s.handleNovelAIImageError(ctx, c, account, resp, novelAIModelForAction(upstreamModel, normalizedNovelAIRequestAction(parsed)))
	}
	zipBody, err := readNovelAIResponseBody(resp.Body)
	if err != nil {
		return nil, err
	}
	images, err := extractNovelAIImages(zipBody)
	if err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, errors.New("NovelAI response contained no images")
	}
	if parsed.NovelAI != nil && parsed.NovelAI.preparedInpaint != nil {
		for index := range images {
			images[index].Data, err = compositeNovelAIInpaintImage(images[index].Data, parsed.NovelAI.preparedInpaint)
			if err != nil {
				return nil, err
			}
		}
	}
	anlasUsage.Samples = len(images)
	anlas := calculateNovelAIAnlas(anlasUsage, novelAIHasActiveOpusSubscription(account, time.Now()))

	data := make([]map[string]string, 0, len(images))
	outputSizes := make([]string, 0, len(images))
	for _, image := range images {
		data = append(data, map[string]string{"b64_json": base64.StdEncoding.EncodeToString(image.Data)})
		outputSizes = append(outputSizes, fmt.Sprintf("%dx%d", anlasUsage.Width, anlasUsage.Height))
	}
	c.JSON(http.StatusOK, gin.H{"created": time.Now().Unix(), "data": data})

	return &OpenAIForwardResult{
		RequestID:        strings.TrimSpace(resp.Header.Get("x-request-id")),
		Model:            strings.TrimSpace(parsed.Model),
		BillingModel:     upstreamModel,
		UpstreamModel:    novelAIModelForAction(upstreamModel, normalizedNovelAIRequestAction(parsed)),
		UpstreamEndpoint: novelAIGenerateImagePath,
		ResponseHeaders:  resp.Header.Clone(),
		Duration:         time.Since(start),
		ImageCount:       len(images),
		ImageSize:        normalizeNovelAIBillingSize(anlasUsage.Width, anlasUsage.Height),
		ImageInputSize:   fmt.Sprintf("%dx%d", anlasUsage.Width, anlasUsage.Height),
		ImageOutputSizes: outputSizes,
		NovelAIAnlas:     &anlas,
	}, nil
}

func buildNovelAIImageRequest(parsed *OpenAIImagesRequest, model string) ([]byte, string, novelAIAnlasUsage, error) {
	width, height, err := parseNovelAIImageSize(parsed.Size)
	if err != nil {
		return nil, "", novelAIAnlasUsage{}, err
	}
	options := parsed.NovelAI
	if options != nil {
		options.preparedInpaint = nil
	}
	action := normalizedNovelAIRequestAction(parsed)
	steps := novelAIDefaultSteps
	sampler := "k_euler_ancestral"
	scale := 5.0
	cfgRescale := 0.0
	noiseSchedule := "karras"
	ucPreset := 0
	sm, smDyn, qualityTags := false, false, true
	negativePrompt := ""
	if options != nil {
		if options.Steps != nil {
			steps = *options.Steps
		}
		if strings.TrimSpace(options.Sampler) != "" {
			sampler = strings.ToLower(strings.TrimSpace(options.Sampler))
		}
		if options.CFGScale != nil {
			scale = *options.CFGScale
		}
		if options.CFGRescale != nil {
			cfgRescale = *options.CFGRescale
		}
		if strings.TrimSpace(options.NoiseSchedule) != "" {
			noiseSchedule = strings.ToLower(strings.TrimSpace(options.NoiseSchedule))
		}
		if options.UCPreset != nil {
			ucPreset = *options.UCPreset
		}
		if options.SMEA != nil {
			sm = *options.SMEA
		}
		if options.SMEADyn != nil {
			smDyn = *options.SMEADyn
		}
		if options.QualityTags != nil {
			qualityTags = *options.QualityTags
		}
		negativePrompt = strings.TrimSpace(options.UndesiredContent)
		if negativePrompt == "" {
			negativePrompt = strings.TrimSpace(options.NegativePrompt)
		}
	}
	if smDyn && !sm {
		return nil, "", novelAIAnlasUsage{}, errors.New("novelai.smea_dyn requires novelai.smea=true")
	}
	if action != novelAIActionGenerate {
		sm = false
		smDyn = false
	}

	parameters := map[string]any{
		"params_version":       3,
		"width":                width,
		"height":               height,
		"scale":                scale,
		"sampler":              sampler,
		"steps":                steps,
		"n_samples":            parsed.N,
		"ucPreset":             ucPreset,
		"qualityToggle":        qualityTags,
		"autoSmea":             false,
		"sm":                   sm,
		"sm_dyn":               smDyn,
		"dynamic_thresholding": false,
		"cfg_rescale":          cfgRescale,
		"noise_schedule":       noiseSchedule,
		"legacy":               false,
		"add_original_image":   false,
		"negative_prompt":      negativePrompt,
	}
	anlasStrength := 0.0
	if action == novelAIActionImg2Img {
		input, inputErr := validatedNovelAIInput(options, false)
		if inputErr != nil {
			return nil, "", novelAIAnlasUsage{}, inputErr
		}
		imageBase64, inputErr := normalizeNovelAISourceImage(input, width, height)
		if inputErr != nil {
			return nil, "", novelAIAnlasUsage{}, inputErr
		}
		strength := 0.7
		noise := 0.0
		if options.Strength != nil {
			strength = *options.Strength
		}
		if options.Noise != nil {
			noise = *options.Noise
		}
		parameters["image"] = imageBase64
		parameters["strength"] = strength
		parameters["noise"] = noise
		parameters["color_correct"] = false
		anlasStrength = strength
	}
	if action == novelAIActionInfill {
		input, inputErr := validatedNovelAIInput(options, false)
		if inputErr != nil {
			return nil, "", novelAIAnlasUsage{}, inputErr
		}
		mask, inputErr := validatedNovelAIInput(options, true)
		if inputErr != nil {
			return nil, "", novelAIAnlasUsage{}, inputErr
		}
		if input.Width != mask.Width || input.Height != mask.Height {
			return nil, "", novelAIAnlasUsage{}, errors.New("novelai.mask dimensions must match novelai.image")
		}
		imageBase64, maskBase64, preparedInpaint, inputErr := prepareNovelAIInpaintInputs(input, mask, width, height)
		if inputErr != nil {
			return nil, "", novelAIAnlasUsage{}, inputErr
		}
		options.preparedInpaint = preparedInpaint
		inpaintStrength := 1.0
		if options.InpaintStrength != nil {
			inpaintStrength = *options.InpaintStrength
		}
		parameters["image"] = imageBase64
		parameters["mask"] = maskBase64
		parameters["inpaintImg2ImgStrength"] = inpaintStrength
		if inpaintStrength != 1 {
			parameters["img2img"] = map[string]any{"strength": inpaintStrength, "color_correct": true}
		}
		anlasStrength = inpaintStrength
	}

	referenceCount := 0
	if options != nil && len(options.References) > 0 {
		referenceImages := make([]string, 0, len(options.References))
		referenceDescriptions := make([]any, 0, len(options.References))
		informationExtracted := make([]float64, 0, len(options.References))
		strengthValues := make([]float64, 0, len(options.References))
		secondaryStrengthValues := make([]float64, 0, len(options.References))
		for index, reference := range options.References {
			input, inputErr := validatedNovelAIReference(options, index)
			if inputErr != nil {
				return nil, "", novelAIAnlasUsage{}, inputErr
			}
			imageBase64, inputErr := normalizeNovelAIPreciseReference(input)
			if inputErr != nil {
				return nil, "", novelAIAnlasUsage{}, inputErr
			}
			description := strings.ToLower(strings.TrimSpace(reference.Description))
			if description == "" {
				description = "character&style"
			}
			information := 1.0
			strength := 1.0
			fidelity := 1.0
			if reference.InformationExtracted != nil {
				information = *reference.InformationExtracted
			}
			if reference.Strength != nil {
				strength = *reference.Strength
			}
			if reference.Fidelity != nil {
				fidelity = *reference.Fidelity
			}
			referenceImages = append(referenceImages, imageBase64)
			referenceDescriptions = append(referenceDescriptions, map[string]any{
				"caption":   map[string]any{"base_caption": description, "char_captions": []any{}},
				"legacy_uc": false,
			})
			informationExtracted = append(informationExtracted, information)
			strengthValues = append(strengthValues, strength)
			secondaryStrengthValues = append(secondaryStrengthValues, 1-fidelity)
		}
		parameters["director_reference_images"] = referenceImages
		parameters["director_reference_descriptions"] = referenceDescriptions
		parameters["director_reference_information_extracted"] = informationExtracted
		parameters["director_reference_strength_values"] = strengthValues
		parameters["director_reference_secondary_strength_values"] = secondaryStrengthValues
		referenceCount = len(referenceImages)
	}
	if options != nil && options.Seed != nil {
		parameters["seed"] = *options.Seed
	}
	if strings.HasPrefix(model, "nai-diffusion-4") {
		characters := []NovelAICharacterPrompt(nil)
		if options != nil {
			characters = options.Characters
		}
		parameters["use_coords"] = novelAICharactersUseCoords(characters)
		parameters["legacy_uc"] = false
		parameters["v4_prompt"] = novelAIV4Prompt(parsed.Prompt, characters, false)
		parameters["v4_negative_prompt"] = novelAIV4Prompt(negativePrompt, characters, true)
	}

	requestJSON, err := json.Marshal(map[string]any{
		"input":      parsed.Prompt,
		"model":      novelAIModelForAction(model, action),
		"action":     action,
		"parameters": parameters,
	})
	if err != nil {
		return nil, "", novelAIAnlasUsage{}, fmt.Errorf("encode NovelAI request: %w", err)
	}
	return requestJSON, "application/json", novelAIAnlasUsage{
		Width: width, Height: height, Steps: steps, Samples: parsed.N, SMEA: sm, SMEADyn: smDyn,
		Strength: anlasStrength, HasStrength: action != novelAIActionGenerate, ReferenceCount: referenceCount,
	}, nil
}

func normalizedNovelAIRequestAction(parsed *OpenAIImagesRequest) string {
	if parsed == nil || parsed.NovelAI == nil {
		return novelAIActionGenerate
	}
	action, err := normalizeNovelAIAction(parsed.NovelAI.Action)
	if err != nil {
		return novelAIActionGenerate
	}
	return action
}

func validatedNovelAIInput(options *NovelAIImageOptions, mask bool) (*novelAIInputImage, error) {
	if options == nil {
		return nil, errors.New("novelai options are required")
	}
	if mask {
		if options.validatedMask != nil {
			return options.validatedMask, nil
		}
		return decodeNovelAIInputImage(options.Mask, "novelai.mask")
	}
	if options.validatedImage != nil {
		return options.validatedImage, nil
	}
	return decodeNovelAIInputImage(options.Image, "novelai.image")
}

func validatedNovelAIReference(options *NovelAIImageOptions, index int) (*novelAIInputImage, error) {
	if options == nil || index < 0 || index >= len(options.References) {
		return nil, errors.New("NovelAI precise reference image is required")
	}
	if index < len(options.validatedReferences) && options.validatedReferences[index] != nil {
		return options.validatedReferences[index], nil
	}
	return decodeNovelAIInputImage(options.References[index].Image, fmt.Sprintf("novelai.references[%d].image", index))
}

func novelAIV4Prompt(caption string, characters []NovelAICharacterPrompt, negative bool) map[string]any {
	charCaptions := make([]any, 0, len(characters))
	for _, character := range characters {
		characterCaption := strings.TrimSpace(character.Prompt)
		if negative {
			characterCaption = strings.TrimSpace(character.NegativePrompt)
		} else if gender := strings.ToLower(strings.TrimSpace(character.Gender)); gender != "" {
			if characterCaption == "" {
				characterCaption = gender
			} else {
				characterCaption = gender + ", " + characterCaption
			}
		}
		center := map[string]float64{"x": 0.5, "y": 0.5}
		if character.Center != nil {
			center = map[string]float64{"x": character.Center.X, "y": character.Center.Y}
		}
		charCaptions = append(charCaptions, map[string]any{
			"char_caption": characterCaption,
			"centers":      []any{center},
		})
	}

	useCoords := !negative && novelAICharactersUseCoords(characters)
	return map[string]any{
		"caption": map[string]any{
			"base_caption":  strings.TrimSpace(caption),
			"char_captions": charCaptions,
		},
		"use_coords": useCoords,
		"use_order":  !negative,
		"legacy_uc":  false,
	}
}

func novelAICharactersUseCoords(characters []NovelAICharacterPrompt) bool {
	for _, character := range characters {
		if character.Center != nil {
			return true
		}
	}
	return false
}

func calculateNovelAIAnlas(usage novelAIAnlasUsage, opusSubscription bool) int {
	if usage.Width <= 0 || usage.Height <= 0 || usage.Steps <= 0 || usage.Samples <= 0 {
		return 0
	}
	area := float64(usage.Width * usage.Height)
	base := math.Ceil(2.951823174884865e-6*area + 5.753298233447344e-7*area*float64(usage.Steps))
	multiplier := 1.0
	if usage.SMEADyn {
		multiplier = 1.4
	} else if usage.SMEA {
		multiplier = 1.2
	}
	strength := 1.0
	if usage.HasStrength {
		strength = usage.Strength
	}
	perImage := int(math.Ceil(base * multiplier * strength))
	if perImage < 2 {
		perImage = 2
	}
	billableSamples := usage.Samples
	if opusSubscription && usage.ReferenceCount == 0 && int64(usage.Width)*int64(usage.Height) <= 1024*1024 && usage.Steps <= 28 {
		billableSamples--
	}
	if billableSamples < 0 {
		billableSamples = 0
	}
	return perImage*billableSamples + 5*usage.ReferenceCount*usage.Samples
}

func novelAIHasActiveOpusSubscription(account *Account, now time.Time) bool {
	if account == nil || account.Extra == nil || novelAIJSONInt64(account.Extra["novelai_subscription_tier"]) != 3 {
		return false
	}
	expiresAt := novelAIJSONInt64(account.Extra["novelai_subscription_expires_at"])
	if expiresAt <= 0 {
		return false
	}
	// NovelAI currently returns Unix seconds. Accept milliseconds as well so a
	// proxy-normalized account snapshot cannot accidentally lose the Opus rule.
	if expiresAt > 100000000000 {
		expiresAt /= 1000
	}
	return time.Unix(expiresAt, 0).After(now)
}

func normalizeNovelAIBillingSize(width, height int) string {
	if int64(width)*int64(height) <= 1024*1024 {
		return ImageBillingSize1K
	}
	return ImageBillingSize2K
}

type novelAIExtractedImage struct {
	Name string
	Data []byte
}

func readNovelAIResponseBody(reader io.Reader) ([]byte, error) {
	limited := io.LimitReader(reader, novelAIMaxZIPBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read NovelAI response: %w", err)
	}
	if len(body) > novelAIMaxZIPBytes {
		return nil, errors.New("NovelAI ZIP response exceeds the size limit")
	}
	return body, nil
}

func extractNovelAIImages(body []byte) ([]novelAIExtractedImage, error) {
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, fmt.Errorf("invalid NovelAI ZIP response: %w", err)
	}
	if len(reader.File) > novelAIMaxImages {
		return nil, fmt.Errorf("NovelAI ZIP contains more than %d files", novelAIMaxImages)
	}
	images := make([]novelAIExtractedImage, 0, len(reader.File))
	total := int64(0)
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := filepath.Base(file.Name)
		if name != file.Name || name == "." || name == ".." || strings.Contains(file.Name, `\`) || strings.ContainsRune(file.Name, '\x00') {
			return nil, errors.New("NovelAI ZIP contains an unsafe file name")
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".png" && ext != ".webp" {
			return nil, fmt.Errorf("NovelAI ZIP contains unsupported file %q", name)
		}
		if file.UncompressedSize64 > novelAIMaxImageBytes {
			return nil, fmt.Errorf("NovelAI image %q exceeds the size limit", name)
		}
		opened, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open NovelAI image %q: %w", name, err)
		}
		imageData, readErr := io.ReadAll(io.LimitReader(opened, novelAIMaxImageBytes+1))
		closeErr := opened.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read NovelAI image %q: %w", name, readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close NovelAI image %q: %w", name, closeErr)
		}
		if len(imageData) > novelAIMaxImageBytes {
			return nil, fmt.Errorf("NovelAI image %q exceeds the size limit", name)
		}
		contentType := http.DetectContentType(imageData)
		if contentType != "image/png" && contentType != "image/webp" {
			return nil, fmt.Errorf("NovelAI file %q is not a valid PNG or WebP image", name)
		}
		total += int64(len(imageData))
		if total > novelAIMaxZIPBytes {
			return nil, errors.New("NovelAI extracted images exceed the total size limit")
		}
		images = append(images, novelAIExtractedImage{Name: name, Data: imageData})
	}
	return images, nil
}

func (s *OpenAIGatewayService) handleNovelAIImageError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	resp *http.Response,
	model string,
) (*OpenAIForwardResult, error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, novelAIMaxErrorBytes+1))
	if len(body) > novelAIMaxErrorBytes {
		body = body[:novelAIMaxErrorBytes]
	}
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	setOpsUpstreamError(c, resp.StatusCode, message, "")
	upstreamURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		upstreamURL = safeUpstreamURL(resp.Request.URL.String())
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  strings.TrimSpace(resp.Header.Get("x-request-id")),
		UpstreamURL:        upstreamURL,
		Kind:               "novelai_error",
		Message:            message,
	})

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		_ = s.accountRepo.SetError(ctx, account.ID, "NovelAI authentication failed: "+message)
		return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: body}
	case resp.StatusCode == http.StatusPaymentRequired:
		_ = s.accountRepo.SetRateLimited(ctx, account.ID, time.Now().Add(10*time.Minute))
		return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: body}
	case resp.StatusCode == http.StatusTooManyRequests:
		_ = s.accountRepo.SetRateLimited(ctx, account.ID, time.Now().Add(time.Minute))
		return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: body}
	case resp.StatusCode >= http.StatusInternalServerError:
		return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: body}
	default:
		logger.L().Warn("novelai.images.upstream_user_error",
			zap.Int64("account_id", account.ID),
			zap.String("model", model),
			zap.Int("status_code", resp.StatusCode),
			zap.String("message", message),
		)
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return s.handleOpenAIImagesErrorResponse(ctx, resp, c, account, model)
	}
}
