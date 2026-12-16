package mcpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type alertChainRoundTripFunc func(*http.Request) (*http.Response, error)

func (f alertChainRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func alertChainTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func newAlertChainTestClient(t *testing.T, transport alertChainRoundTripFunc) *djadminClient {
	t.Helper()
	client, err := newDJAdminClient("https://djadmin.example.test/prefix", "reader", "fake-password")
	if err != nil {
		t.Fatal(err)
	}
	client.http.Transport = transport
	return client
}

func TestAlertNotificationChainProjection(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want string
	}{
		{
			name: "aggregate deliveries and omit personal details and free text",
			data: `{
				"alert":{"id":42,"alertname":"private-name","labels":{"secret":"private-value"}},
				"policy_tree":{"matched_path":"private-name","levels":[{"miss_reason":"private-error"}],"final_policy":{
					"id":91,"name":"private-name","matchers":[{"value":"private-value"}],
					"event_allowed":true,"notify_on_firing":true,"notify_on_resolved":false,
					"user_groups_limited":true,"user_group_ids":[95],"user_group_names":["private-name"],
					"media_inherited":true,"effective_media_ids":[92,93]}},
				"event":{"id":94,"event_type":"firing","status":"partial_muted","attempt_count":2,"error":"private-error",
					"maintenance_windows":[{"id":96,"title":"private-name"}]},
				"medias":[
					{"id":92,"name":"private-name","config":{"webhook":"https://private.example.test/secret"},
						"bindings":[{"id":97,"user_id":98,"username":"private-user","recipients":["private@example.test"]}],
						"event":{"error":"private-error"},"deliveries":[
							{"user_id":98,"username":"private-user","address":"private@example.test","status":"failed","error":"private-error"},
							{"status":"suppressed"},{"status":"private@example.test"},{"status":"pending"}]},
					{"id":93,"deliveries":[{"status":"success"},{"status":"sending"}]}],
				"summary_issues":["private-error"]
			}`,
			want: `{"history_id":42,"strategy":{"event_allowed":true,"notify_on_firing":true,"notify_on_resolved":false,"user_groups_limited":true,"media_inherited":true,"outlet_count":2,"muted":false},"event":{"event_type":"firing","status":"partial_muted","attempt_count":2,"maintenance_window_count":1},"deliveries":{"pending":1,"sending":1,"success":1,"failed":1,"suppressed":1,"unknown":1}}`,
		},
		{
			name: "policy mute does not erase top-level event",
			data: `{"alert":{"id":42},"policy_tree":{"final_policy":{
				"event_allowed":false,"notify_on_firing":false,"notify_on_resolved":false,
				"user_groups_limited":false,"media_inherited":false,"effective_media_ids":[]}},
				"event":{"event_type":"private@example.test","status":"private-error","attempt_count":0,"maintenance_windows":[]},"medias":[]}`,
			want: `{"history_id":42,"strategy":{"event_allowed":false,"notify_on_firing":false,"notify_on_resolved":false,"user_groups_limited":false,"media_inherited":false,"outlet_count":0,"muted":true},"event":{"event_type":"unknown","status":"unknown","attempt_count":0,"maintenance_window_count":0},"deliveries":{"pending":0,"sending":0,"success":0,"failed":0,"suppressed":0,"unknown":0}}`,
		},
		{
			name: "configured outlet without event or deliveries",
			data: `{"alert":{"id":42},"policy_tree":{"final_policy":{
				"event_allowed":true,"notify_on_firing":false,"notify_on_resolved":true,
				"user_groups_limited":false,"media_inherited":false,"effective_media_ids":[92]}},
				"event":null,"medias":[{"event":null,"deliveries":[]}]}`,
			want: `{"history_id":42,"strategy":{"event_allowed":true,"notify_on_firing":false,"notify_on_resolved":true,"user_groups_limited":false,"media_inherited":false,"outlet_count":1,"muted":false},"event":null,"deliveries":{"pending":0,"sending":0,"success":0,"failed":0,"suppressed":0,"unknown":0}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := newAlertChainTestClient(t, func(r *http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 1:
					if r.Method != http.MethodPost || r.URL.Path != "/prefix/sys/login" {
						t.Fatalf("unexpected login request: %s %s", r.Method, r.URL)
					}
					return alertChainTestResponse(200, `{"code":200,"data":{"token":"test-jwt"}}`), nil
				case 2:
					if r.Method != http.MethodGet || r.URL.Path != "/prefix/monitor/alert-notification/chain/42/" ||
						r.URL.RawQuery != "" || r.Body != nil || r.Header.Get("Authorization") != "test-jwt" {
						t.Fatalf("unexpected chain request: %s %s", r.Method, r.URL)
					}
					return alertChainTestResponse(200, `{"code":200,"data":`+tc.data+`}`), nil
				default:
					t.Fatalf("unexpected extra request: %s %s", r.Method, r.URL)
					return nil, nil
				}
			})
			_, got, err := client.getAlertNotificationChain(t.Context(), nil, alertChainInput{HistoryID: 42})
			if err != nil || calls != 2 {
				t.Fatalf("got %d requests and error %v, want 2 requests and no error", calls, err)
			}
			raw, err := json.Marshal(got)
			if err != nil || string(raw) != tc.want {
				t.Fatalf("got %s (%v), want %s", raw, err, tc.want)
			}
		})
	}
}

func TestAlertNotificationChainErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   int64
		http int
		body string
		want string
	}{
		{"missing ID", 0, 0, "", "history_id must be a positive integer"},
		{"negative ID", -42, 0, "", "history_id must be a positive integer"},
		{"transport failure", 42, 0, "", "could not read djadmin alert notification chain"},
		{"HTTP failure", 42, 403, `private-error`, "could not read djadmin alert notification chain"},
		{"not found business error", 42, 200, `{"code":404,"msg":"private-error"}`, "could not read djadmin alert notification chain"},
		{"malformed JSON", 42, 200, `{"code":200,"data":`, "could not read djadmin alert notification chain"},
		{"missing data", 42, 200, `{"code":200,"data":null}`, "invalid djadmin alert notification chain"},
		{"wrong history", 42, 200, `{"code":200,"data":{"alert":{"id":43},"policy_tree":{"final_policy":{
			"event_allowed":false,"notify_on_firing":false,"notify_on_resolved":false,"user_groups_limited":false,
			"media_inherited":false,"effective_media_ids":[]}},"event":null,"medias":[]}}`, "invalid djadmin alert notification chain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newAlertChainTestClient(t, func(r *http.Request) (*http.Response, error) {
				if tc.id <= 0 {
					t.Fatal("invalid history ID triggered an upstream request")
				}
				if r.URL.Path == "/prefix/sys/login" {
					return alertChainTestResponse(200, `{"code":200,"data":{"token":"test-jwt"}}`), nil
				}
				if tc.http == 0 {
					return nil, errors.New("private-error")
				}
				return alertChainTestResponse(tc.http, tc.body), nil
			})
			_, got, err := client.getAlertNotificationChain(t.Context(), nil, alertChainInput{HistoryID: tc.id})
			if err == nil || err.Error() != tc.want || got != (alertChainResult{}) {
				t.Fatalf("got %+v, %v; want no data and %q", got, err, tc.want)
			}
		})
	}
}
