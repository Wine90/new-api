package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workbuddyStyleUpstreamModelList is shaped like the /v1/models response of the
// upstream gateway this feature targets: flat capability fields, absent keys for
// unknown values, and a boolean that is only ever sent when true.
const workbuddyStyleUpstreamModelList = `{
	"object": "list",
	"data": [
		{
			"id": "cn:claude-sonnet-4.5",
			"object": "model",
			"created": 1753600000,
			"owned_by": "workbuddy",
			"name": "Claude Sonnet 4.5",
			"vendor": "anthropic",
			"credits": "x0.29",
			"description": "Claude Sonnet 4.5",
			"context_length": 200000,
			"max_output_tokens": 64000,
			"max_allowed_size": 20,
			"reasoning_supported_efforts": ["low", "medium", "high", "max"],
			"reasoning_default_effort": "high",
			"reasoning_summary": "auto",
			"supports_images": true,
			"supports_reasoning": true,
			"supports_tool_call": true,
			"can_disable_thinking": true
		},
		{
			"id": "cn:plain-model",
			"object": "model",
			"created": 1753600000,
			"owned_by": "workbuddy",
			"context_length": 1000000,
			"supports_images": false,
			"only_reasoning": false
		},
		{
			"id": "cn:bare-model",
			"object": "model",
			"created": 1753600000,
			"owned_by": "workbuddy"
		}
	]
}`

var storedModelMetadataKeys = map[string]struct{}{
	"context_length":              {},
	"max_output_tokens":           {},
	"max_allowed_size":            {},
	"reasoning_supported_efforts": {},
	"reasoning_default_effort":    {},
	"reasoning_summary":           {},
	"supports_images":             {},
	"supports_reasoning":          {},
	"supports_tool_call":          {},
	"only_reasoning":              {},
	"can_disable_thinking":        {},
}

func createChannelModelMetadataTestUser(t *testing.T, userID int, role int, group string) {
	t.Helper()

	require.NoError(t, model.DB.Create(&model.User{
		Id:       userID,
		Username: fmt.Sprintf("channel-model-metadata-user-%d", userID),
		Password: "password",
		Role:     role,
		Group:    group,
		AffCode:  fmt.Sprintf("aff-%d", userID),
		Status:   common.UserStatusEnabled,
	}).Error)
}

func callFetchUpstreamModels(t *testing.T, channelID int) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	id := strconv.Itoa(channelID)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/channel/fetch_models/"+id, nil)
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	FetchUpstreamModels(ctx)
	return recorder
}

func callUpdateChannel(t *testing.T, operatorID int, body string) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(body))
	ctx.Set("id", operatorID)
	ctx.Set("role", common.RoleRootUser)
	UpdateChannel(ctx)
	return recorder
}

// listModelsRaw calls the public model list as a plain user and returns every
// entry as raw JSON so a test can tell an absent key from a false value.
func listModelsRaw(t *testing.T, userID int) map[string]map[string]any {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", userID)
	ListModels(ctx, constant.ChannelTypeOpenAI)

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	entries := make(map[string]map[string]any, len(payload.Data))
	for _, item := range payload.Data {
		id, _ := item["id"].(string)
		entries[id] = item
	}
	return entries
}

func TestChannelModelCapabilitiesEndToEndFromFetchToPublicModelList(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}))
	createChannelModelMetadataTestUser(t, 1000, common.RoleRootUser, "default")
	createChannelModelMetadataTestUser(t, 1003, common.RoleCommonUser, "default")

	receivedAuthorization := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuthorization <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(workbuddyStyleUpstreamModelList))
	}))
	defer upstream.Close()

	baseURL := upstream.URL
	const channelKey = "sk-upstream-secret"
	require.NoError(t, db.Create(&model.Channel{
		Id:      701,
		Type:    constant.ChannelTypeOpenAI,
		Key:     channelKey,
		BaseURL: &baseURL,
		Name:    "workbuddy-gateway",
		Group:   "default",
		Status:  common.ChannelStatusEnabled,
	}).Error)

	fetchRecorder := callFetchUpstreamModels(t, 701)
	require.Equal(t, http.StatusOK, fetchRecorder.Code)
	assert.Contains(t, fetchRecorder.Body.String(), `"success":true`)
	assert.Contains(t, fetchRecorder.Body.String(), "cn:claude-sonnet-4.5")
	assert.Equal(t, "Bearer "+channelKey, <-receivedAuthorization)

	stored, err := model.GetChannelById(701, true)
	require.NoError(t, err)
	require.NotNil(t, stored.ModelMetadata)
	assert.NotContains(t, *stored.ModelMetadata, channelKey)
	assert.NotContains(t, *stored.ModelMetadata, "Authorization")
	assert.NotContains(t, *stored.ModelMetadata, upstream.URL)
	var storedEntries map[string]map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*stored.ModelMetadata, &storedEntries))
	require.Contains(t, storedEntries, "cn:claude-sonnet-4.5")
	require.Contains(t, storedEntries, "cn:plain-model")
	require.NotContains(t, storedEntries, "cn:bare-model", "a model that declares nothing stores nothing")
	for modelID, entry := range storedEntries {
		for key := range entry {
			_, allowed := storedModelMetadataKeys[key]
			assert.Truef(t, allowed, "stored metadata of %s has non-whitelisted key %q", modelID, key)
		}
	}

	saveRecorder := callUpdateChannel(t, 1000, `{"id":701,"models":"cn:claude-sonnet-4.5,cn:plain-model,cn:bare-model","group":"default"}`)
	require.Equal(t, http.StatusOK, saveRecorder.Code)
	assert.Contains(t, saveRecorder.Body.String(), `"success":true`)

	entries := listModelsRaw(t, 1003)
	claude, ok := entries["cn:claude-sonnet-4.5"]
	require.True(t, ok)
	assert.Equal(t, float64(200000), claude["context_length"])
	assert.Equal(t, float64(64000), claude["max_output_tokens"])
	assert.Equal(t, float64(20), claude["max_allowed_size"])
	assert.Equal(t, []any{"low", "medium", "high", "max"}, claude["reasoning_supported_efforts"])
	assert.Equal(t, "high", claude["reasoning_default_effort"])
	assert.Equal(t, "auto", claude["reasoning_summary"])
	assert.Equal(t, true, claude["supports_images"])
	assert.Equal(t, true, claude["supports_reasoning"])
	assert.Equal(t, true, claude["supports_tool_call"])
	assert.Equal(t, true, claude["can_disable_thinking"])
	_, onlyReasoningPresent := claude["only_reasoning"]
	assert.False(t, onlyReasoningPresent, "an undeclared capability must not appear")

	plain, ok := entries["cn:plain-model"]
	require.True(t, ok)
	assert.Equal(t, float64(1000000), plain["context_length"])
	assert.Equal(t, false, plain["supports_images"], "an explicitly reported false must be published as false")
	assert.Equal(t, false, plain["only_reasoning"])
	for _, absentKey := range []string{"max_output_tokens", "max_allowed_size", "reasoning_supported_efforts", "reasoning_default_effort", "supports_reasoning"} {
		_, present := plain[absentKey]
		assert.Falsef(t, present, "undeclared %q must not appear", absentKey)
	}

	bare, ok := entries["cn:bare-model"]
	require.True(t, ok)
	for key := range storedModelMetadataKeys {
		_, present := bare[key]
		assert.Falsef(t, present, "a model without upstream metadata must not publish %q", key)
	}

	// Saving a shorter model list prunes the removed model's snapshot and keeps
	// the untouched model's snapshot.
	secondSave := callUpdateChannel(t, 1000, `{"id":701,"models":"cn:claude-sonnet-4.5,cn:bare-model","group":"default"}`)
	require.Equal(t, http.StatusOK, secondSave.Code)
	assert.Contains(t, secondSave.Body.String(), `"success":true`)

	pruned, err := model.GetChannelById(701, true)
	require.NoError(t, err)
	require.NotNil(t, pruned.ModelMetadata)
	var prunedEntries map[string]map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*pruned.ModelMetadata, &prunedEntries))
	assert.Contains(t, prunedEntries, "cn:claude-sonnet-4.5")
	assert.NotContains(t, prunedEntries, "cn:plain-model")
}

func TestListModelsKeepsLegacyShapeForChannelsWithoutMetadata(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	createChannelModelMetadataTestUser(t, 1103, common.RoleCommonUser, "default")

	require.NoError(t, db.Create(&model.Channel{
		Id:     711,
		Type:   constant.ChannelTypeOpenAI,
		Key:    "legacy-channel-key",
		Name:   "legacy-channel",
		Group:  "default",
		Status: common.ChannelStatusEnabled,
		Models: "legacy-model",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group: "default", Model: "legacy-model", ChannelId: 711, Enabled: true,
	}).Error)

	entries := listModelsRaw(t, 1103)
	legacy, ok := entries["legacy-model"]
	require.True(t, ok)
	for key := range storedModelMetadataKeys {
		_, present := legacy[key]
		assert.Falsef(t, present, "a channel without metadata must not publish %q", key)
	}
	assert.Equal(t, "model", legacy["object"])
	assert.Equal(t, float64(1626777600), legacy["created"])
	assert.Equal(t, "openai", legacy["owned_by"])
}

func TestListModelsAggregatesCapabilityConflictsAcrossChannels(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	createChannelModelMetadataTestUser(t, 1203, common.RoleCommonUser, "default")

	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 721, Type: constant.ChannelTypeOpenAI, Key: "conflict-key-a", Name: "conflict-a", Group: "default", Status: common.ChannelStatusEnabled, Models: "conflict-model"},
		{Id: 722, Type: constant.ChannelTypeOpenAI, Key: "conflict-key-b", Name: "conflict-b", Group: "default", Status: common.ChannelStatusEnabled, Models: "conflict-model"},
		{Id: 723, Type: constant.ChannelTypeOpenAI, Key: "conflict-key-c", Name: "conflict-c", Group: "other", Status: common.ChannelStatusEnabled, Models: "conflict-model"},
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "conflict-model", ChannelId: 721, Enabled: true},
		{Group: "default", Model: "conflict-model", ChannelId: 722, Enabled: true},
		// A channel of another group must not contribute to this user's view.
		{Group: "other", Model: "conflict-model", ChannelId: 723, Enabled: true},
	}).Error)

	contextLengthA, contextLengthB, hiddenContextLength := 1000000, 200000, 8000
	maxOutputA, maxOutputB := 128000, 32000
	trueValue, falseValue := true, false
	require.NoError(t, model.SaveChannelModelMetadata(721, map[string]dto.ModelCapabilities{
		"conflict-model": {
			ContextLength:             &contextLengthA,
			MaxOutputTokens:           &maxOutputA,
			ReasoningSupportedEfforts: []string{"low", "high", "max"},
			ReasoningDefaultEffort:    stringPointer("max"),
			SupportsImages:            &trueValue,
			SupportsToolCall:          &trueValue,
		},
	}))
	require.NoError(t, model.SaveChannelModelMetadata(722, map[string]dto.ModelCapabilities{
		"conflict-model": {
			ContextLength:             &contextLengthB,
			MaxOutputTokens:           &maxOutputB,
			ReasoningSupportedEfforts: []string{"high"},
			ReasoningDefaultEffort:    stringPointer("high"),
			SupportsImages:            &falseValue,
		},
	}))
	require.NoError(t, model.SaveChannelModelMetadata(723, map[string]dto.ModelCapabilities{
		"conflict-model": {ContextLength: &hiddenContextLength},
	}))

	entries := listModelsRaw(t, 1203)
	conflict, ok := entries["conflict-model"]
	require.True(t, ok)
	assert.Equal(t, float64(200000), conflict["context_length"], "the smallest declared context wins")
	assert.Equal(t, float64(32000), conflict["max_output_tokens"], "the smallest declared output wins")
	assert.Equal(t, false, conflict["supports_images"], "one explicit false wins over true")
	assert.Equal(t, true, conflict["supports_tool_call"], "a capability every declaring channel reports as true stays true")
	assert.Equal(t, []any{"high"}, conflict["reasoning_supported_efforts"], "the effort list is the intersection")
	assert.Equal(t, "high", conflict["reasoning_default_effort"])
	_, supportsReasoningPresent := conflict["supports_reasoning"]
	assert.False(t, supportsReasoningPresent, "a capability no channel declares must not appear")
}

func TestListModelsResolvesModelMappingMetadataChain(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	createChannelModelMetadataTestUser(t, 1303, common.RoleCommonUser, "default")

	modelMapping := `{"public-alias":"upstream-hop","upstream-hop":"upstream-target","loop-a":"loop-b","loop-b":"loop-a"}`
	require.NoError(t, db.Create(&model.Channel{
		Id:           731,
		Type:         constant.ChannelTypeOpenAI,
		Key:          "mapping-key",
		Name:         "mapping-channel",
		Group:        "default",
		Status:       common.ChannelStatusEnabled,
		Models:       "public-alias,loop-a",
		ModelMapping: &modelMapping,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "public-alias", ChannelId: 731, Enabled: true},
		{Group: "default", Model: "loop-a", ChannelId: 731, Enabled: true},
	}).Error)

	aliasContext, hopContext, loopContext := 32000, 111111, 64000
	require.NoError(t, model.SaveChannelModelMetadata(731, map[string]dto.ModelCapabilities{
		"upstream-target": {ContextLength: &aliasContext},
		"upstream-hop":    {ContextLength: &hopContext},
		"loop-b":          {ContextLength: &loopContext},
	}))

	entries := listModelsRaw(t, 1303)
	alias, ok := entries["public-alias"]
	require.True(t, ok)
	assert.Equal(t, float64(32000), alias["context_length"], "the chain target's metadata is used")

	looped, ok := entries["loop-a"]
	require.True(t, ok)
	assert.Equal(t, float64(64000), looped["context_length"], "a mapping loop ends at the last model before the repeat")
}

func stringPointer(value string) *string {
	return &value
}
