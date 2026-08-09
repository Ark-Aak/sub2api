package middleware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// applyAPIKeyModelRedirect applies a single key-level alias hop before routing.
func applyAPIKeyModelRedirect(c *gin.Context, apiKey *service.APIKey) *apiKeyModelResponseWriter {
	if c == nil || c.Request == nil || apiKey == nil || len(apiKey.ModelMapping) == 0 {
		return nil
	}

	sourceModel, geminiModel, ok := apiKeyRequestModel(c)
	if !ok {
		_ = rewriteAPIKeyAdditionalModels(c.Request, apiKey)
		return nil
	}
	targetModel, matched := apiKey.ResolveModelMapping(sourceModel)
	if !matched {
		_ = rewriteAPIKeyAdditionalModels(c.Request, apiKey)
		return nil
	}

	if geminiModel {
		rewriteAPIKeyGeminiParams(c, targetModel)
	} else if err := rewriteAPIKeyRequestModel(c.Request, targetModel); err != nil {
		return nil
	}
	_ = rewriteAPIKeyAdditionalModels(c.Request, apiKey)

	trace := service.NewAPIKeyModelRedirectTrace(sourceModel, sourceModel, targetModel)
	ctx := service.WithAPIKeyModelRedirectTrace(c.Request.Context(), trace)
	ctx = context.WithValue(ctx, ctxkey.ClientModel, strings.TrimSpace(sourceModel))
	c.Request = c.Request.WithContext(ctx)
	writer := &apiKeyModelResponseWriter{ResponseWriter: c.Writer, ctx: ctx}
	c.Writer = writer
	return writer
}

func apiKeyRequestModel(c *gin.Context) (string, bool, bool) {
	if isAPIKeyGeminiModelEndpoint(c.Request.URL.Path) {
		model := apiKeyGeminiModelFromParams(c)
		return model, true, model != ""
	}
	model, err := apiKeyModelFromRequest(c.Request)
	return model, false, err == nil && model != ""
}

func rewriteAPIKeyAdditionalModels(request *http.Request, apiKey *service.APIKey) error {
	if request == nil || apiKey == nil {
		return nil
	}
	mediaType, _, _ := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if strings.HasPrefix(mediaType, "multipart/") || request.Body == nil {
		return nil
	}
	body, err := readAndRestoreAPIKeyRequestBody(request)
	if err != nil {
		return err
	}
	rewritten, err := service.RewriteAPIKeyAdditionalModels(body, apiKey.ModelMapping)
	if err != nil {
		return err
	}
	setAPIKeyRequestBody(request, rewritten)
	return nil
}

type apiKeyModelResponseWriter struct {
	gin.ResponseWriter
	ctx           context.Context
	streamPending []byte
	streaming     bool
}

func (w *apiKeyModelResponseWriter) WriteHeader(code int) {
	w.Header().Del("Content-Length")
	w.ResponseWriter.WriteHeader(code)
}

func (w *apiKeyModelResponseWriter) WriteHeaderNow() {
	w.Header().Del("Content-Length")
	w.ResponseWriter.WriteHeaderNow()
}

func (w *apiKeyModelResponseWriter) Write(data []byte) (int, error) {
	w.Header().Del("Content-Length")
	if w.streaming || strings.Contains(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream") {
		w.streaming = true
		return w.writeEventStream(data)
	}
	rewritten := service.RestoreAPIKeyModelResponse(w.ctx, data)
	_, err := w.ResponseWriter.Write(rewritten)
	return len(data), err
}

func (w *apiKeyModelResponseWriter) writeEventStream(data []byte) (int, error) {
	w.streamPending = append(w.streamPending, data...)
	boundary := bytes.LastIndexByte(w.streamPending, '\n')
	if boundary < 0 {
		return len(data), nil
	}

	complete := w.streamPending[:boundary+1]
	rewritten := service.RestoreAPIKeyModelResponse(w.ctx, complete)
	if _, err := w.ResponseWriter.Write(rewritten); err != nil {
		return 0, err
	}
	w.streamPending = append(w.streamPending[:0], w.streamPending[boundary+1:]...)
	return len(data), nil
}

func (w *apiKeyModelResponseWriter) finalize() {
	if len(w.streamPending) == 0 {
		return
	}
	w.Header().Del("Content-Length")
	rewritten := service.RestoreAPIKeyModelResponse(w.ctx, w.streamPending)
	_, _ = w.ResponseWriter.Write(rewritten)
	w.streamPending = nil
}

func (w *apiKeyModelResponseWriter) WriteString(value string) (int, error) {
	return w.Write([]byte(value))
}

func (w *apiKeyModelResponseWriter) Flush() {
	w.Header().Del("Content-Length")
	w.ResponseWriter.Flush()
}

func isAPIKeyGeminiModelEndpoint(path string) bool {
	return strings.Contains(path, "/v1beta/models/")
}

func apiKeyGeminiModelFromParams(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if model := strings.TrimPrefix(strings.TrimSpace(c.Param("model")), "/"); model != "" {
		return model
	}
	modelAction := strings.TrimPrefix(strings.TrimSpace(c.Param("modelAction")), "/")
	if separator := strings.LastIndex(modelAction, ":"); separator > 0 {
		return strings.TrimSpace(modelAction[:separator])
	}
	return ""
}

func rewriteAPIKeyGeminiParams(c *gin.Context, targetModel string) {
	for i := range c.Params {
		switch c.Params[i].Key {
		case "model":
			c.Params[i].Value = targetModel
		case "modelAction":
			value := strings.TrimPrefix(c.Params[i].Value, "/")
			if separator := strings.LastIndex(value, ":"); separator > 0 {
				c.Params[i].Value = "/" + targetModel + value[separator:]
			}
		}
	}
}

func apiKeyModelFromRequest(request *http.Request) (string, error) {
	if request == nil || request.Body == nil {
		return "", errors.New("request body is empty")
	}
	mediaType, _, _ := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if strings.HasPrefix(mediaType, "multipart/") {
		return apiKeyMultipartModel(request)
	}
	body, err := readAndRestoreAPIKeyRequestBody(request)
	if err != nil {
		return "", err
	}
	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if model == "" {
		return "", errors.New("request model is empty")
	}
	return model, nil
}

func rewriteAPIKeyRequestModel(request *http.Request, targetModel string) error {
	mediaType, _, _ := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if strings.HasPrefix(mediaType, "multipart/") {
		return rewriteAPIKeyMultipartModel(request, targetModel)
	}
	body, err := readAndRestoreAPIKeyRequestBody(request)
	if err != nil {
		return err
	}
	rewritten, err := sjson.SetBytes(body, "model", targetModel)
	if err != nil {
		return err
	}
	setAPIKeyRequestBody(request, rewritten)
	return nil
}

func readAndRestoreAPIKeyRequestBody(request *http.Request) ([]byte, error) {
	if request == nil || request.Body == nil {
		return nil, errors.New("request body is empty")
	}
	rawBody, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	setAPIKeyRequestBody(request, rawBody)
	encoding := strings.ToLower(strings.TrimSpace(request.Header.Get("Content-Encoding")))
	if encoding == "" || encoding == "identity" {
		return rawBody, nil
	}
	decodeRequest := request.Clone(request.Context())
	decodeRequest.Body = io.NopCloser(bytes.NewReader(rawBody))
	decodeRequest.ContentLength = int64(len(rawBody))
	decodedBody, err := pkghttputil.ReadRequestBodyWithPrealloc(decodeRequest)
	if err != nil {
		return nil, err
	}
	request.Header.Del("Content-Encoding")
	setAPIKeyRequestBody(request, decodedBody)
	return decodedBody, nil
}

func setAPIKeyRequestBody(request *http.Request, body []byte) {
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
}

func apiKeyMultipartModel(request *http.Request) (string, error) {
	body, err := readAndRestoreAPIKeyRequestBody(request)
	if err != nil {
		return "", err
	}
	mediaType, params, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return "", errors.New("invalid multipart request")
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, nextErr := reader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return "", nextErr
		}
		if part.FormName() == "model" && part.FileName() == "" {
			value, readErr := io.ReadAll(part)
			if readErr != nil {
				return "", readErr
			}
			return strings.TrimSpace(string(value)), nil
		}
	}
	return "", errors.New("request model is empty")
}

func rewriteAPIKeyMultipartModel(request *http.Request, targetModel string) error {
	body, err := readAndRestoreAPIKeyRequestBody(request)
	if err != nil {
		return err
	}
	mediaType, params, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return errors.New("invalid multipart request")
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var output bytes.Buffer
	writer := multipart.NewWriter(&output)
	found := false
	for {
		part, nextErr := reader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nextErr
		}
		target, createErr := writer.CreatePart(part.Header)
		if createErr != nil {
			return createErr
		}
		if part.FormName() == "model" && part.FileName() == "" {
			_, err = io.WriteString(target, targetModel)
			found = true
		} else {
			_, err = io.Copy(target, part)
		}
		if err != nil {
			return err
		}
	}
	if !found {
		return errors.New("request model is empty")
	}
	if err := writer.Close(); err != nil {
		return err
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	setAPIKeyRequestBody(request, output.Bytes())
	return nil
}
