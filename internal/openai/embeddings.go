package openai

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// EndpointEmbeddings is the embeddings route.
const EndpointEmbeddings = "/v1/embeddings"

const (
	defaultEmbeddingDims = 1536
	maxEmbeddingDims     = 8192
)

// EmbeddingsRequest is a parsed POST /v1/embeddings request.
type EmbeddingsRequest struct {
	Model          string
	Inputs         []string
	Dimensions     int
	EncodingFormat string
}

// EmbeddingsResponse is the OpenAI embeddings list envelope.
type EmbeddingsResponse struct {
	Object string          `json:"object"`
	Data   []EmbeddingItem `json:"data"`
	Model  string          `json:"model"`
	Usage  EmbeddingUsage  `json:"usage"`
}

// EmbeddingItem is one vector entry in EmbeddingsResponse.
type EmbeddingItem struct {
	Object    string `json:"object"`
	Index     int    `json:"index"`
	Embedding any    `json:"embedding"`
}

// EmbeddingUsage counts input tokens for embeddings.
type EmbeddingUsage struct {
	PromptTokens int `json:"prompt_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// ParseEmbeddings validates a POST /v1/embeddings body.
func ParseEmbeddings(raw []byte) (*EmbeddingsRequest, *APIError) {
	body, apiErr := decodeBody(raw)
	if apiErr != nil {
		return nil, apiErr
	}
	model, apiErr := requireModel(body)
	if apiErr != nil {
		return nil, apiErr
	}
	rawInput, ok := body["input"]
	if !ok || rawInput == nil {
		return nil, InvalidRequest("input: field required")
	}

	inputs, apiErr := parseEmbeddingInputs(rawInput)
	if apiErr != nil {
		return nil, apiErr
	}

	dims := defaultEmbeddingDims
	if rawDims, ok := body["dimensions"]; ok && rawDims != nil {
		num, ok := rawDims.(json.Number)
		if !ok {
			return nil, InvalidRequest("dimensions: must be an integer")
		}
		d, err := num.Int64()
		if err != nil || d < 1 || d > maxEmbeddingDims {
			return nil, InvalidRequest("dimensions: must be between 1 and %d", maxEmbeddingDims)
		}
		dims = int(d)
	}

	format := "float"
	if rawFmt, ok := body["encoding_format"]; ok && rawFmt != nil {
		s, ok := rawFmt.(string)
		if !ok || (s != "float" && s != "base64") {
			return nil, InvalidRequest("encoding_format: must be 'float' or 'base64'")
		}
		format = s
	}

	return &EmbeddingsRequest{
		Model:          model,
		Inputs:         inputs,
		Dimensions:     dims,
		EncodingFormat: format,
	}, nil
}

func parseEmbeddingInputs(raw any) ([]string, *APIError) {
	switch v := raw.(type) {
	case string:
		return []string{v}, nil
	case []any:
		if len(v) == 0 {
			return nil, InvalidRequest("input: must not be empty")
		}
		if _, isNum := v[0].(json.Number); isNum {
			toks, err := formatIntSlice(v)
			if err != nil {
				return nil, err
			}
			return []string{toks}, nil
		}
		out := make([]string, 0, len(v))
		for i, item := range v {
			switch x := item.(type) {
			case string:
				out = append(out, x)
			case []any:
				toks, err := formatIntSlice(x)
				if err != nil {
					return nil, err
				}
				out = append(out, toks)
			default:
				return nil, InvalidRequest("input.%d: must be a string or token array", i)
			}
		}
		return out, nil
	default:
		return nil, InvalidRequest("input: must be a string or array")
	}
}

func formatIntSlice(arr []any) (string, *APIError) {
	parts := make([]string, len(arr))
	for i, item := range arr {
		n, ok := item.(json.Number)
		if !ok {
			return "", InvalidRequest("input: token arrays must contain integers")
		}
		iv, err := n.Int64()
		if err != nil {
			return "", InvalidRequest("input: token arrays must contain integers")
		}
		parts[i] = fmt.Sprintf("%d", iv)
	}
	return "[" + strings.Join(parts, ",") + "]", nil
}

// BuildEmbeddings generates deterministic, unit-normalized vectors for req.
func BuildEmbeddings(req *EmbeddingsRequest) *EmbeddingsResponse {
	items := make([]EmbeddingItem, len(req.Inputs))
	promptTokens := 0
	for i, input := range req.Inputs {
		promptTokens += Tokens(input)
		vec := deterministicVector(req.Model, input, req.Dimensions)
		var val any = vec
		if req.EncodingFormat == "base64" {
			val = encodeFloat32Base64(vec)
		}
		items[i] = EmbeddingItem{
			Object:    "embedding",
			Index:     i,
			Embedding: val,
		}
	}
	return &EmbeddingsResponse{
		Object: "list",
		Data:   items,
		Model:  req.Model,
		Usage: EmbeddingUsage{
			PromptTokens: promptTokens,
			TotalTokens:  promptTokens,
		},
	}
}

func deterministicVector(model, input string, dims int) []float32 {
	seed := sha256.Sum256([]byte(model + "\x00" + input))
	vec := make([]float32, dims)
	var sumSq float64
	var counter uint32
	for i := 0; i < dims; {
		var buf [36]byte
		copy(buf[:32], seed[:])
		binary.LittleEndian.PutUint32(buf[32:], counter)
		block := sha256.Sum256(buf[:])
		counter++
		for off := 0; off+4 <= len(block) && i < dims; off += 4 {
			raw := int32(binary.LittleEndian.Uint32(block[off : off+4]))
			val := float64(raw) / float64(1<<31)
			vec[i] = float32(val)
			sumSq += float64(vec[i]) * float64(vec[i])
			i++
		}
	}
	norm := math.Sqrt(sumSq)
	if norm == 0 {
		vec[0] = 1
		return vec
	}
	inv := float32(1.0 / norm)
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func encodeFloat32Base64(vec []float32) string {
	raw := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(raw)
}
