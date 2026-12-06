package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTelemostLinkUsesLatestVersionAndRecoversFromConflicts(t *testing.T) {
	const chat = "0/0/4002e2a2-8153-4f8a-a07d-c8878f7effcc"
	const hash = "55b59a9c-9ce0-715f-c676-5fa65da51007"
	const version int64 = 1796475243639220
	var reads, writes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "OAuth test-token" ||
			r.Header.Get("X-Application-Id") != "Yamb-web" || r.Header.Get("X-Version") != "5" {
			t.Error("unexpected Telemost request headers")
		}
		var body struct {
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		if err := r.ParseMultipartForm(16 << 10); err != nil || json.Unmarshal([]byte(r.FormValue("request")), &body) != nil {
			t.Error("Telemost RPC request is not a multipart JSON field")
			w.WriteHeader(400)
			return
		}
		switch body.Method {
		case "create_chat":
			if string(body.Params["name"]) != `"1 Группа 23 Поток"` ||
				string(body.Params["permissions"]) != `{"users":[]}` ||
				string(body.Params["is_public"]) != `true` {
				t.Error("unexpected create_chat params")
			}
			fmt.Fprintf(w, `{"status":"ok","data":{"chat":{"chat_id":%q,"version":%d,"public":false},"errors":[]}}`, chat, version)
		case "get_chats_info":
			if len(body.Params) != 1 || string(body.Params["chat_id"]) != fmt.Sprintf("%q", chat) {
				t.Error("lookup did not use the correct chat ID")
			}
			n := reads.Add(1)
			if writes.Load() == 2 {
				fmt.Fprintf(w, `{"status":"ok","data":{"chats":[{"chat_id":%q,"version":%d,"public":true,"invite_hash":%q}]}}`, chat, version+n, hash)
				return
			}
			fmt.Fprintf(w, `{"status":"ok","data":{"chats":[{"chat_id":%q,"version":%d,"public":false}]}}`, chat, version+n)
		case "set_chat_info":
			n := writes.Add(1)
			if len(body.Params) != 3 || string(body.Params["public"]) != "true" ||
				string(body.Params["chat_id"]) != fmt.Sprintf("%q", chat) ||
				string(body.Params["version"]) != fmt.Sprint(version+n) {
				t.Error("set_chat_info did not use the latest version")
			}
			if n == 1 {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"status":"error","data":{"code":"chat_version_is_mismatch"}}`)
				return
			}
			fmt.Fprintf(w, `{"status":"ok","data":{"chat_id":%q,"version":%d,"public":true,"invite_hash":%q}}`, chat, version+50, hash)
		default:
			t.Error("unknown or obsolete RPC method")
		}
	}))
	defer server.Close()
	client := telemostClient{Endpoint: server.URL, Token: "test-token", HTTP: server.Client()}
	created, err := client.create(t.Context(), "1 Группа 23 Поток")
	if err != nil {
		t.Fatal(err)
	}
	joined, err := client.enableLink(t.Context(), created.ID)
	if err != nil || joined.InviteHash != hash || reads.Load() != 2 || writes.Load() != 2 {
		t.Fatalf("invite not decoded after the version conflict: %v", err)
	}
	recovered, err := client.enableLink(t.Context(), created.ID)
	if err != nil || recovered.InviteHash != hash || writes.Load() != 2 {
		t.Fatal("an existing invite should be reused without modification")
	}
}
