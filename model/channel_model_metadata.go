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

// channelCapabilityView is what one routable channel reports for a public model
// name. Known is false when the channel serves the model but has no snapshot for
// the model's upstream id, which makes every capability unknown for that
// channel.
type channelCapabilityView struct {
	Known        bool
	Capabilities dto.ModelCapabilities
}

// GetModelCapabilities aggregates, for each public model name, what every
// routable channel declares for it. A channel is routable when the model is in
// its model list for one of the given groups, its ability is enabled and the
// channel is enabled, the same set ListModels already offers the caller. A
// capability is published only when all of those channels confirm it; a channel
// without a snapshot, or without that field, keeps the capability unknown
// instead of letting another channel speak for it.
func GetModelCapabilities(modelNames []string, groups []string) (map[string]dto.ModelCapabilities, error) {
	capabilities := make(map[string]dto.ModelCapabilities)
	names := normalizeLookupValues(modelNames)
	groups = normalizeLookupValues(groups)
	// Without a group there is no routable channel set; never widen the query to
	// every group.
	if len(names) == 0 || len(groups) == 0 {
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
		Where("abilities."+commonGroupCol+" IN ?", groups).
		Order("COALESCE(abilities.priority, 0) DESC").
		Order("abilities.weight DESC").
		Order("abilities.channel_id ASC")
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}

	type channelSnapshot struct {
		Mapping  map[string]string
		Metadata map[string]dto.ModelCapabilities
	}
	snapshotByChannel := make(map[int]channelSnapshot)
	snapshotOf := func(row channelRow) channelSnapshot {
		if snapshot, ok := snapshotByChannel[row.ChannelID]; ok {
			return snapshot
		}
		channel := &Channel{Id: row.ChannelID, ModelMapping: row.ModelMapping, ModelMetadata: row.ModelMetadata}
		snapshot := channelSnapshot{
			Mapping:  channel.modelMappingMap(),
			Metadata: channel.GetModelMetadata(),
		}
		snapshotByChannel[row.ChannelID] = snapshot
		return snapshot
	}

	viewsByModel := make(map[string][]channelCapabilityView)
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
		view := channelCapabilityView{}
		// Only the snapshot of the model's upstream id describes this channel's
		// model. Falling back to the pre-redirection name would publish the
		// source model's capabilities as the target's.
		if declared, ok := snapshot.Metadata[resolveMappedModelName(snapshot.Mapping, row.Model)]; ok && !declared.IsEmpty() {
			view.Known = true
			view.Capabilities = declared
		}
		viewsByModel[row.Model] = append(viewsByModel[row.Model], view)
	}

	for modelName, views := range viewsByModel {
		if aggregated, ok := aggregateModelCapabilities(views); ok {
			capabilities[modelName] = aggregated
		}
	}
	return capabilities, nil
}

// aggregateModelCapabilities combines the views of every routable channel for
// one public model name without overstating any of them. Every channel must
// confirm a value before it is published: a boolean needs all channels to
// declare it (and any false wins), a size needs every channel to declare it
// (smallest wins), and the effort list is the intersection of every channel's
// list. A value one channel leaves unknown is dropped for everyone.
func aggregateModelCapabilities(views []channelCapabilityView) (dto.ModelCapabilities, bool) {
	if len(views) == 0 {
		return dto.ModelCapabilities{}, false
	}
	aggregated := dto.ModelCapabilities{
		ContextLength:      confirmedIntCapability(views, func(c dto.ModelCapabilities) *int { return c.ContextLength }),
		MaxOutputTokens:    confirmedIntCapability(views, func(c dto.ModelCapabilities) *int { return c.MaxOutputTokens }),
		MaxAllowedSize:     confirmedIntCapability(views, func(c dto.ModelCapabilities) *int { return c.MaxAllowedSize }),
		SupportsImages:     confirmedBoolCapability(views, func(c dto.ModelCapabilities) *bool { return c.SupportsImages }),
		SupportsReasoning:  confirmedBoolCapability(views, func(c dto.ModelCapabilities) *bool { return c.SupportsReasoning }),
		SupportsToolCall:   confirmedBoolCapability(views, func(c dto.ModelCapabilities) *bool { return c.SupportsToolCall }),
		OnlyReasoning:      confirmedBoolCapability(views, func(c dto.ModelCapabilities) *bool { return c.OnlyReasoning }),
		CanDisableThinking: confirmedBoolCapability(views, func(c dto.ModelCapabilities) *bool { return c.CanDisableThinking }),
		ReasoningSummary:   confirmedSummary(views),
	}
	if efforts := confirmedEfforts(views); len(efforts) > 0 {
		aggregated.ReasoningSupportedEfforts = efforts
		aggregated.ReasoningDefaultEffort = confirmedDefaultEffort(views, efforts)
	}
	if aggregated.IsEmpty() {
		return dto.ModelCapabilities{}, false
	}
	return aggregated, true
}

// confirmedBoolCapability reports a boolean only when every routable channel
// declares it: true when all declare true, false when any declares false, and
// unknown as soon as one channel does not declare it.
func confirmedBoolCapability(views []channelCapabilityView, pick func(dto.ModelCapabilities) *bool) *bool {
	var confirmed *bool
	for _, view := range views {
		if !view.Known {
			return nil
		}
		declared := pick(view.Capabilities)
		if declared == nil {
			return nil
		}
		if confirmed == nil {
			value := *declared
			confirmed = &value
			continue
		}
		if !*declared {
			value := false
			confirmed = &value
		}
	}
	return confirmed
}

// confirmedIntCapability reports a size only when every routable channel
// declares it, as the smallest declared value.
func confirmedIntCapability(views []channelCapabilityView, pick func(dto.ModelCapabilities) *int) *int {
	var confirmed *int
	for _, view := range views {
		if !view.Known {
			return nil
		}
		declared := pick(view.Capabilities)
		if declared == nil {
			return nil
		}
		if confirmed == nil || *declared < *confirmed {
			value := *declared
			confirmed = &value
		}
	}
	return confirmed
}

// confirmedEfforts reports the effort intersection only when every routable
// channel declares a non-empty list, ordered like the first channel's list.
func confirmedEfforts(views []channelCapabilityView) []string {
	var confirmed []string
	for index, view := range views {
		if !view.Known || len(view.Capabilities.ReasoningSupportedEfforts) == 0 {
			return nil
		}
		if index == 0 {
			confirmed = append([]string(nil), view.Capabilities.ReasoningSupportedEfforts...)
			continue
		}
		confirmed = intersectEfforts(confirmed, view.Capabilities.ReasoningSupportedEfforts)
	}
	return confirmed
}

// confirmedDefaultEffort reports a default effort only when every channel that
// declares one agrees and that value is inside the published intersection.
func confirmedDefaultEffort(views []channelCapabilityView, efforts []string) *string {
	var confirmed *string
	for _, view := range views {
		if !view.Known || view.Capabilities.ReasoningDefaultEffort == nil {
			continue
		}
		declared := *view.Capabilities.ReasoningDefaultEffort
		if confirmed == nil {
			value := declared
			confirmed = &value
			continue
		}
		if *confirmed != declared {
			return nil
		}
	}
	if confirmed == nil || !slices.Contains(efforts, *confirmed) {
		return nil
	}
	return confirmed
}

// confirmedSummary reports a summary mode only when every routable channel
// declares the same value.
func confirmedSummary(views []channelCapabilityView) *string {
	var confirmed *string
	for _, view := range views {
		if !view.Known || view.Capabilities.ReasoningSummary == nil {
			return nil
		}
		declared := *view.Capabilities.ReasoningSummary
		if confirmed == nil {
			value := declared
			confirmed = &value
			continue
		}
		if *confirmed != declared {
			return nil
		}
	}
	return confirmed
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
