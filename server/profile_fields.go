package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	profileSchemaKey = "profile_fields_schema_v1"
	profileValuesKey = "profile_fields_values_v1:"
	maxProfileFields = 20
	maxProfileLabel  = 40
	maxProfileValue  = 200
)

type profileField struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	ShowOnCard bool   `json:"showOnCard"`
}

type profileSchema struct {
	Revision string         `json:"revision"`
	Fields   []profileField `json:"fields"`
}

type profileEntry struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

func decodeProfileRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		http.Error(w, "无效的请求来源", http.StatusForbidden)
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "无效的请求内容", http.StatusBadRequest)
		return false
	}
	return true
}

func (p *Plugin) profileStorageError(w http.ResponseWriter, err error) {
	p.API.LogError("custom profile storage failed", "error", err.Error())
	http.Error(w, "暂时无法读取或保存个人资料，请重试", http.StatusInternalServerError)
}

func writeProfileJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func (p *Plugin) loadProfileSchema() (profileSchema, []byte, error) {
	schema := profileSchema{Fields: []profileField{}}
	raw, appErr := p.API.KVGet(profileSchemaKey)
	if appErr != nil {
		return schema, nil, appErr
	}
	if raw != nil {
		err := json.Unmarshal(raw, &schema)
		return schema, raw, err
	}
	return schema, nil, nil
}

func (p *Plugin) handleProfileSchema(w http.ResponseWriter, r *http.Request) {
	if !p.API.HasPermissionTo(r.Header.Get("Mattermost-User-ID"), model.PermissionManageSystem) {
		http.Error(w, "只有系统管理员可以管理个人资料属性", http.StatusForbidden)
		return
	}
	schema, raw, err := p.loadProfileSchema()
	if err != nil {
		p.profileStorageError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		writeProfileJSON(w, schema)
		return
	}

	var draft profileSchema
	if !decodeProfileRequest(w, r, &draft) {
		return
	}
	if draft.Revision != schema.Revision {
		http.Error(w, "字段配置已更新，请重新载入后再编辑", http.StatusConflict)
		return
	}
	if draft.Fields == nil || len(draft.Fields) > maxProfileFields {
		http.Error(w, "最多配置 20 个属性，清空时请提交空列表", http.StatusBadRequest)
		return
	}

	remaining := make(map[string]bool, len(schema.Fields))
	for _, field := range schema.Fields {
		remaining[field.ID] = true
	}
	labels := make(map[string]bool, len(draft.Fields))
	for i := range draft.Fields {
		field := &draft.Fields[i]
		field.Label = strings.TrimSpace(field.Label)
		label := strings.ToLower(field.Label)
		if label == "" || utf8.RuneCountInString(label) > maxProfileLabel || strings.ContainsAny(label, "\r\n") || labels[label] {
			http.Error(w, "属性名称需为 1–40 个字符的单行文本，且不能重复", http.StatusBadRequest)
			return
		}
		labels[label] = true
		if field.ID == "" {
			field.ID = model.NewId()
			continue
		}
		if !remaining[field.ID] {
			http.Error(w, "属性标识无效或重复，请重新载入配置", http.StatusBadRequest)
			return
		}
		delete(remaining, field.ID)
	}

	draft.Revision = model.NewId()
	updated, _ := json.Marshal(draft)
	saved, appErr := p.API.KVCompareAndSet(profileSchemaKey, raw, updated)
	if appErr != nil {
		p.profileStorageError(w, appErr)
		return
	}
	if !saved {
		http.Error(w, "字段配置已更新，请重新载入后再编辑", http.StatusConflict)
		return
	}
	writeProfileJSON(w, draft)
}

func (p *Plugin) canReadProfileFields(viewer, target string) bool {
	if viewer == target || p.API.HasPermissionTo(viewer, model.PermissionViewMembers) {
		return true
	}
	teams, err := p.API.GetTeamsForUser(viewer)
	if err != nil {
		return false
	}
	for _, team := range teams {
		if p.API.HasPermissionToTeam(viewer, team.Id, model.PermissionViewMembers) {
			member, memberErr := p.API.GetTeamMember(team.Id, target)
			if memberErr == nil && member != nil && member.DeleteAt == 0 {
				return true
			}
		}
	}
	return false
}

func (p *Plugin) handleProfileValues(w http.ResponseWriter, r *http.Request) {
	viewer := r.Header.Get("Mattermost-User-ID")
	target := r.URL.Query().Get("user_id")
	card := target != ""
	if !card {
		target = viewer
	}
	if !model.IsValidId(target) || (card && r.Method != http.MethodGet) {
		http.Error(w, "无效的个人资料请求", http.StatusBadRequest)
		return
	}
	if card && !p.canReadProfileFields(viewer, target) {
		http.Error(w, "无权查看该用户的资料", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodPost {
		p.saveProfileValue(w, r, viewer)
		return
	}
	schema, _, err := p.loadProfileSchema()
	if err != nil {
		p.profileStorageError(w, err)
		return
	}

	entries := []profileEntry{}
	if len(schema.Fields) == 0 {
		writeProfileJSON(w, entries)
		return
	}
	values, _, err := p.loadProfileValues(target)
	if err != nil {
		p.profileStorageError(w, err)
		return
	}
	for _, field := range schema.Fields {
		value := values[field.ID]
		if !card || (field.ShowOnCard && value != "") {
			entries = append(entries, profileEntry{ID: field.ID, Label: field.Label, Value: value})
		}
	}
	writeProfileJSON(w, entries)
}

func (p *Plugin) loadProfileValues(userID string) (map[string]string, []byte, error) {
	values := make(map[string]string)
	raw, appErr := p.API.KVGet(profileValuesKey + userID)
	if appErr != nil {
		return nil, nil, appErr
	}
	if raw != nil {
		err := json.Unmarshal(raw, &values)
		return values, raw, err
	}
	return values, nil, nil
}

func (p *Plugin) saveProfileValue(w http.ResponseWriter, r *http.Request, userID string) {
	var input struct {
		ID    string  `json:"id"`
		Value *string `json:"value"`
	}
	if !decodeProfileRequest(w, r, &input) {
		return
	}
	if input.Value == nil {
		http.Error(w, "缺少属性值", http.StatusBadRequest)
		return
	}
	value := strings.TrimSpace(*input.Value)
	if utf8.RuneCountInString(value) > maxProfileValue || strings.ContainsAny(value, "\r\n") {
		http.Error(w, "属性值需为 200 个字符以内的单行文本", http.StatusBadRequest)
		return
	}

	for attempt := 0; attempt < 3; attempt++ {
		values, raw, err := p.loadProfileValues(userID)
		if err != nil {
			p.profileStorageError(w, err)
			return
		}
		// Read the schema after the value snapshot so pruning cannot erase values
		// written by another request using a newer schema.
		schema, _, err := p.loadProfileSchema()
		if err != nil {
			p.profileStorageError(w, err)
			return
		}
		active := make(map[string]bool, len(schema.Fields))
		for _, field := range schema.Fields {
			active[field.ID] = true
		}
		if !active[input.ID] {
			http.Error(w, "该属性已移除，请关闭并重新打开个人资料", http.StatusConflict)
			return
		}
		for id := range values {
			if !active[id] {
				delete(values, id)
			}
		}
		if value == "" {
			delete(values, input.ID)
		} else {
			values[input.ID] = value
		}
		updated, _ := json.Marshal(values)
		saved, appErr := p.API.KVCompareAndSet(profileValuesKey+userID, raw, updated)
		if appErr != nil {
			p.profileStorageError(w, appErr)
			return
		}
		if saved {
			writeProfileJSON(w, struct {
				Value string `json:"value"`
			}{Value: value})
			return
		}
	}
	http.Error(w, "资料正在被更新，请重试", http.StatusConflict)
}
