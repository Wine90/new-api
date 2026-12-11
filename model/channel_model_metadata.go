package model

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// channelModelMetadataColumn is the channel column holding the capability
// snapshot of the channel's upstream model list, keyed by upstream model id.
const channelModelMetadataColumn = "model_metadata"

// GetModelMetadata parses the capability snapshot stored on the channel. The
// returned map is keyed by upstream model id; an empty or unparsable column
// means the channel has no snapshot, as on every channel created before the
// snapshot existed.
func (channel *Channel) GetModelMetadata() map[string]dto.ModelCapabilities {
	if channel == nil || channel.ModelMetadata == nil {
		return nil
	}
	raw := strings.TrimSpace(*channel.ModelMetadata)
	if raw == "" || raw == "{}" {
		return nil
	}
	metadata := make(map[string]dto.ModelCapabilities)
	if err := common.UnmarshalJsonStr(raw, &metadata); err != nil {
		return nil
	}
	if len(metadata) == 0 {
		return nil
	}
	return metadata
}

// SetModelMetadata encodes metadata into the channel field. Only the
// whitelisted capability fields of dto.ModelCapabilities are encoded, so a
// channel credential or raw upstream payload cannot reach the column.
func (channel *Channel) SetModelMetadata(metadata map[string]dto.ModelCapabilities) error {
	raw := ""
	if len(metadata) > 0 {
		encoded, err := common.Marshal(metadata)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	channel.ModelMetadata = &raw
	return nil
}

// modelMappingMap returns the channel's model redirection as a source to target
// map, or nil when the channel has none.
func (channel *Channel) modelMappingMap() map[string]string {
	if channel == nil {
		return nil
	}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw == "" || raw == "{}" {
		return nil
	}
	parsed := make(map[string]string)
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return nil
	}
	mapping := make(map[string]string, len(parsed))
	for source, target := range parsed {
		source = strings.TrimSpace(source)
		target = strings.TrimSpace(target)
		if source == "" || target == "" {
			continue
		}
		mapping[source] = target
	}
	if len(mapping) == 0 {
		return nil
	}
	return mapping
}

// resolveMappedModelName follows the model redirection chain of mapping from
// modelName to its upstream target, like relay does for a request. A chain that
// loops ends at the last model before the repeat instead of hanging.
func resolveMappedModelName(mapping map[string]string, modelName string) string {
	current := modelName
	visited := map[string]struct{}{current: {}}
	for {
		target, ok := mapping[current]
		if !ok || target == "" {
			return current
		}
		if _, seen := visited[target]; seen {
			return current
		}
		visited[target] = struct{}{}
		current = target
	}
}

// servedUpstreamModelIDs lists the upstream model ids the channel's public
// model list resolves to: every listed model name and every redirection chain
// target reachable from it.
func (channel *Channel) servedUpstreamModelIDs() map[string]struct{} {
	mapping := channel.modelMappingMap()
	ids := make(map[string]struct{})
	for _, modelName := range channel.GetModels() {
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			continue
		}
		ids[modelName] = struct{}{}
		if upstreamID := resolveMappedModelName(mapping, modelName); upstreamID != "" {
			ids[upstreamID] = struct{}{}
		}
	}
	return ids
}

// SaveChannelModelMetadata merges a capability snapshot fetched from the
// channel's upstream model list into the stored column, keyed by upstream model
// id. A fetched id without any declared capability drops its stored entry; ids
// the response did not mention keep theirs until the channel is saved.
func SaveChannelModelMetadata(channelID int, fetched map[string]dto.ModelCapabilities) error {
	if channelID <= 0 || len(fetched) == 0 {
		return nil
	}
	storedChannel := &Channel{Id: channelID}
	if err := DB.Select("id", channelModelMetadataColumn).First(storedChannel, "id = ?", channelID).Error; err != nil {
		return err
	}
	stored := storedChannel.GetModelMetadata()
	if stored == nil {
		stored = make(map[string]dto.ModelCapabilities)
	}
	changed := false
	for modelID, capabilities := range fetched {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		if capabilities.IsEmpty() {
			if _, ok := stored[modelID]; ok {
				delete(stored, modelID)
				changed = true
			}
			continue
		}
		stored[modelID] = capabilities
		changed = true
	}
	if !changed {
		return nil
	}
	if err := storedChannel.SetModelMetadata(stored); err != nil {
		return err
	}
	return DB.Model(&Channel{}).Where("id = ?", channelID).
		Update(channelModelMetadataColumn, storedChannel.ModelMetadata).Error
}

// PruneChannelModelMetadata drops capability entries for upstream model ids the
// channel no longer serves after its model list changed.
func PruneChannelModelMetadata(channel *Channel) error {
	if channel == nil || channel.Id <= 0 {
		return nil
	}
	storedChannel := &Channel{Id: channel.Id}
	if err := DB.Select("id", channelModelMetadataColumn).First(storedChannel, "id = ?", channel.Id).Error; err != nil {
		return err
	}
	stored := storedChannel.GetModelMetadata()
	if len(stored) == 0 {
		return nil
	}
	served := channel.servedUpstreamModelIDs()
	kept := make(map[string]dto.ModelCapabilities, len(stored))
	for modelID, capabilities := range stored {
		if _, ok := served[modelID]; ok {
			kept[modelID] = capabilities
		}
	}
	if len(kept) == len(stored) {
		return nil
	}
	if err := storedChannel.SetModelMetadata(kept); err != nil {
		return err
	}
	return DB.Model(&Channel{}).Where("id = ?", channel.Id).
		Update(channelModelMetadataColumn, storedChannel.ModelMetadata).Error
}

// GetModelCapabilities aggregates, for each public model name, the capability
// metadata of the enabled channels that serve it in the given groups. Only
// channels the caller can already route to are read, so the result never widens
// visibility; a model with no channel snapshot has no entry.
func GetModelCapabilities(modelNames []string, groups []string) (map[string]dto.ModelCapabilities, error) {
	capabilities := make(map[string]dto.ModelCapabilities)
	names := normalizeLookupValues(modelNames)
	if len(names) == 0 {
		return capabilities, nil
	}

	type channelRow struct {
		Model         string
		ChannelID     int
		ModelMapping  *string
		ModelMetadata *string
	}
	var rows []channelRow
	query := DB.Table("abilities").
		Select("abilities.model as model, abilities.channel_id as channel_id, channels.model_mapping as model_mapping, channels.model_metadata as model_metadata").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.model IN ? AND abilities.enabled = ? AND channels.status = ?", names, true, common.ChannelStatusEnabled).
		Order("COALESCE(abilities.priority, 0) DESC").
		Order("abilities.weight DESC").
		Order("abilities.channel_id ASC")
	groups = normalizeLookupValues(groups)
	if len(groups) > 0 {
		query = query.Where("abilities."+commonGroupCol+" IN ?", groups)
	}
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}

	type channelSnapshot struct {
		ChannelID int
		Mapping   map[string]string
		Metadata  map[string]dto.ModelCapabilities
	}
	snapshotByChannel := make(map[int]channelSnapshot)
	snapshotOf := func(row channelRow) channelSnapshot {
		if snapshot, ok := snapshotByChannel[row.ChannelID]; ok {
			return snapshot
		}
		channel := &Channel{Id: row.ChannelID, ModelMapping: row.ModelMapping, ModelMetadata: row.ModelMetadata}
		snapshot := channelSnapshot{
			ChannelID: row.ChannelID,
			Mapping:   channel.modelMappingMap(),
			Metadata:  channel.GetModelMetadata(),
		}
		snapshotByChannel[row.ChannelID] = snapshot
		return snapshot
	}

	declaredByModel := make(map[string][]dto.ModelCapabilities)
	seenChannel := make(map[string]map[int]struct{})
	for _, row := range rows {
		if _, ok := seenChannel[row.Model]; !ok {
			seenChannel[row.Model] = make(map[int]struct{})
		}
		if _, ok := seenChannel[row.Model][row.ChannelID]; ok {
			continue
		}
		seenChannel[row.Model][row.ChannelID] = struct{}{}

		snapshot := snapshotOf(row)
		declared, ok := snapshot.Metadata[resolveMappedModelName(snapshot.Mapping, row.Model)]
		if !ok {
			// A snapshot stored before the model was redirected still describes
			// the same upstream model, so fall back to the public name.
			declared, ok = snapshot.Metadata[row.Model]
		}
		if !ok || declared.IsEmpty() {
			continue
		}
		declaredByModel[row.Model] = append(declaredByModel[row.Model], declared)
	}

	for modelName, declared := range declaredByModel {
		if aggregated, ok := aggregateModelCapabilities(declared); ok {
			capabilities[modelName] = aggregated
		}
	}
	return capabilities, nil
}

// aggregateModelCapabilities combines the snapshots of every channel serving
// one public model name without overstating any of them: a boolean is true only
// when every declaring channel says true, a size is the smallest declared
// value, and the effort list is their intersection in the first channel's
// order. A value no channel declares stays unset.
func aggregateModelCapabilities(declared []dto.ModelCapabilities) (dto.ModelCapabilities, bool) {
	if len(declared) == 0 {
		return dto.ModelCapabilities{}, false
	}
	aggregated := dto.ModelCapabilities{}
	var (
		efforts          []string
		effortsDeclared  bool
		declaredDefaults []string
		summary          *string
		summaryConflict  bool
	)
	for _, capabilities := range declared {
		aggregated.ContextLength = minDeclaredInt(aggregated.ContextLength, capabilities.ContextLength)
		aggregated.MaxOutputTokens = minDeclaredInt(aggregated.MaxOutputTokens, capabilities.MaxOutputTokens)
		aggregated.MaxAllowedSize = minDeclaredInt(aggregated.MaxAllowedSize, capabilities.MaxAllowedSize)
		if len(capabilities.ReasoningSupportedEfforts) > 0 {
			if !effortsDeclared {
				efforts = append([]string(nil), capabilities.ReasoningSupportedEfforts...)
				effortsDeclared = true
			} else {
				efforts = intersectEfforts(efforts, capabilities.ReasoningSupportedEfforts)
			}
		}
		if capabilities.ReasoningDefaultEffort != nil {
			declaredDefaults = append(declaredDefaults, *capabilities.ReasoningDefaultEffort)
		}
		if capabilities.ReasoningSummary != nil {
			if summary == nil {
				value := *capabilities.ReasoningSummary
				summary = &value
			} else if *summary != *capabilities.ReasoningSummary {
				summaryConflict = true
			}
		}
		aggregated.SupportsImages = mergeDeclaredBool(aggregated.SupportsImages, capabilities.SupportsImages)
		aggregated.SupportsReasoning = mergeDeclaredBool(aggregated.SupportsReasoning, capabilities.SupportsReasoning)
		aggregated.SupportsToolCall = mergeDeclaredBool(aggregated.SupportsToolCall, capabilities.SupportsToolCall)
		aggregated.OnlyReasoning = mergeDeclaredBool(aggregated.OnlyReasoning, capabilities.OnlyReasoning)
		aggregated.CanDisableThinking = mergeDeclaredBool(aggregated.CanDisableThinking, capabilities.CanDisableThinking)
	}

	if len(efforts) > 0 {
		aggregated.ReasoningSupportedEfforts = efforts
		for _, candidate := range declaredDefaults {
			if slices.Contains(efforts, candidate) {
				value := candidate
				aggregated.ReasoningDefaultEffort = &value
				break
			}
		}
	}
	if summary != nil && !summaryConflict {
		aggregated.ReasoningSummary = summary
	}
	if aggregated.IsEmpty() {
		return dto.ModelCapabilities{}, false
	}
	return aggregated, true
}

func minDeclaredInt(current *int, next *int) *int {
	if next == nil {
		return current
	}
	if current == nil || *next < *current {
		value := *next
		return &value
	}
	return current
}

func mergeDeclaredBool(current *bool, next *bool) *bool {
	if next == nil {
		return current
	}
	if current == nil {
		value := *next
		return &value
	}
	if !*current || !*next {
		value := false
		return &value
	}
	return current
}

func intersectEfforts(base []string, next []string) []string {
	if len(base) == 0 || len(next) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(next))
	for _, effort := range next {
		allowed[effort] = struct{}{}
	}
	intersection := make([]string, 0, len(base))
	for _, effort := range base {
		if _, ok := allowed[effort]; ok {
			intersection = append(intersection, effort)
		}
	}
	return intersection
}
