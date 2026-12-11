package dto

import "github.com/QuantumNous/new-api/relaykit/types"

// 这里不好动就不动了，本来想独立出来的（
type OpenAIModels struct {
	Id                     string               `json:"id"`
	Object                 string               `json:"object"`
	Created                int                  `json:"created"`
	OwnedBy                string               `json:"owned_by"`
	SupportedEndpointTypes []types.EndpointType `json:"supported_endpoint_types"`
	ModelCapabilities
}

// ModelCapabilities is the optional capability and reasoning-tier metadata a
// channel reports for one upstream model. Every field is optional: nil means
// the channel did not declare it, and the JSON encoder then omits the key
// entirely, so a client can tell "unknown" from an explicit false or zero.
// Only the fields listed here may be stored or published; a channel's
// credentials, base URL, or raw upstream payload never belong in this struct.
type ModelCapabilities struct {
	ContextLength             *int     `json:"context_length,omitempty"`
	MaxOutputTokens           *int     `json:"max_output_tokens,omitempty"`
	MaxAllowedSize            *int     `json:"max_allowed_size,omitempty"`
	ReasoningSupportedEfforts []string `json:"reasoning_supported_efforts,omitempty"`
	ReasoningDefaultEffort    *string  `json:"reasoning_default_effort,omitempty"`
	ReasoningSummary          *string  `json:"reasoning_summary,omitempty"`
	SupportsImages            *bool    `json:"supports_images,omitempty"`
	SupportsReasoning         *bool    `json:"supports_reasoning,omitempty"`
	SupportsToolCall          *bool    `json:"supports_tool_call,omitempty"`
	OnlyReasoning             *bool    `json:"only_reasoning,omitempty"`
	CanDisableThinking        *bool    `json:"can_disable_thinking,omitempty"`
}

// IsEmpty reports whether the capability set declares nothing at all.
func (capabilities ModelCapabilities) IsEmpty() bool {
	return capabilities.ContextLength == nil &&
		capabilities.MaxOutputTokens == nil &&
		capabilities.MaxAllowedSize == nil &&
		len(capabilities.ReasoningSupportedEfforts) == 0 &&
		capabilities.ReasoningDefaultEffort == nil &&
		capabilities.ReasoningSummary == nil &&
		capabilities.SupportsImages == nil &&
		capabilities.SupportsReasoning == nil &&
		capabilities.SupportsToolCall == nil &&
		capabilities.OnlyReasoning == nil &&
		capabilities.CanDisableThinking == nil
}

type AnthropicModel struct {
	ID          string `json:"id"`
	CreatedAt   string `json:"created_at"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

type GeminiModel struct {
	Name                       any   `json:"name"`
	BaseModelId                any   `json:"baseModelId"`
	Version                    any   `json:"version"`
	DisplayName                any   `json:"displayName"`
	Description                any   `json:"description"`
	InputTokenLimit            any   `json:"inputTokenLimit"`
	OutputTokenLimit           any   `json:"outputTokenLimit"`
	SupportedGenerationMethods []any `json:"supportedGenerationMethods"`
	Thinking                   any   `json:"thinking"`
	Temperature                any   `json:"temperature"`
	MaxTemperature             any   `json:"maxTemperature"`
	TopP                       any   `json:"topP"`
	TopK                       any   `json:"topK"`
}
