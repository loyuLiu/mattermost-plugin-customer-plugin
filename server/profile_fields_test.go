package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

type profileTestAPI struct {
	plugin.API
	admin, reader string
	values        map[string][]byte
}

func (api *profileTestAPI) KVGet(key string) ([]byte, *model.AppError) {
	return api.values[key], nil
}

func (api *profileTestAPI) KVCompareAndSet(key string, oldValue, newValue []byte) (bool, *model.AppError) {
	if !bytes.Equal(api.values[key], oldValue) {
		return false, nil
	}
	api.values[key] = newValue
	return true, nil
}

func (api *profileTestAPI) HasPermissionTo(userID string, permission *model.Permission) bool {
	return (userID == api.admin && permission == model.PermissionManageSystem) ||
		(userID == api.reader && permission == model.PermissionViewMembers)
}

func (*profileTestAPI) GetTeamsForUser(string) ([]*model.Team, *model.AppError) {
	return nil, nil
}

func TestProfileFieldsLifecycle(t *testing.T) {
	admin, owner, reader, outsider := model.NewId(), model.NewId(), model.NewId(), model.NewId()
	p := &Plugin{}
	p.API = &profileTestAPI{admin: admin, reader: reader, values: make(map[string][]byte)}
	router := p.initRouter()
	request := func(method, path, user string, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/v1/profile/"+path, bytes.NewReader(raw))
		r.Header.Set("Mattermost-User-ID", user)
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: want %d, got %d (%s)", method, path, status, w.Code, w.Body.String())
		}
		return w
	}

	request(http.MethodGet, "values", "", nil, http.StatusUnauthorized)
	request(http.MethodGet, "fields", owner, nil, http.StatusForbidden)
	request(http.MethodPost, "fields", owner, profileSchema{}, http.StatusForbidden)
	draft := profileSchema{Fields: []profileField{{Label: "部门", ShowOnCard: true}, {Label: "工号"}}}
	var schema profileSchema
	created := request(http.MethodPost, "fields", admin, draft, http.StatusOK)
	if err := json.Unmarshal(created.Body.Bytes(), &schema); err != nil || len(schema.Fields) != 2 || schema.Fields[0].ID == "" {
		t.Fatalf("invalid saved schema: %s (%v)", created.Body.String(), err)
	}
	request(http.MethodPost, "fields", admin, draft, http.StatusConflict)
	dept, number := schema.Fields[0].ID, schema.Fields[1].ID
	card := "values?user_id=" + owner
	request(http.MethodGet, card, outsider, nil, http.StatusForbidden)
	request(http.MethodPost, card, reader, map[string]string{"id": dept, "value": "other user's value"}, http.StatusBadRequest)
	request(http.MethodPost, "values", owner, map[string]string{"id": dept, "value": " 研发 "}, http.StatusOK)
	request(http.MethodPost, "values", owner, map[string]string{"id": number, "value": "A01"}, http.StatusOK)
	request(http.MethodPost, "values", owner, map[string]string{"id": dept, "value": strings.Repeat("测", 201)}, http.StatusBadRequest)

	schema.Fields[0].Label = "所属部门"
	request(http.MethodPost, "fields", admin, schema, http.StatusOK)
	result := request(http.MethodGet, card, reader, nil, http.StatusOK)
	var entries []profileEntry
	if err := json.Unmarshal(result.Body.Bytes(), &entries); err != nil || len(entries) != 1 || entries[0].Label != "所属部门" || entries[0].Value != "研发" {
		t.Fatalf("unexpected card fields: %s (%v)", result.Body.String(), err)
	}
	own := request(http.MethodGet, "values", owner, nil, http.StatusOK)
	if !strings.Contains(own.Body.String(), "A01") {
		t.Fatalf("owner could not read their hidden value: %s", own.Body.String())
	}
	request(http.MethodPost, "values", owner, map[string]string{"id": dept, "value": " "}, http.StatusOK)
	cleared := request(http.MethodGet, card, reader, nil, http.StatusOK)
	if cleared.Body.String() != "[]\n" {
		t.Fatalf("cleared value is visible on card: %s", cleared.Body.String())
	}
}
