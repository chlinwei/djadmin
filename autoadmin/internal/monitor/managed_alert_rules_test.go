package monitor

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/api/response"
	"autoadmin/internal/vmalert"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

func TestManagedAlertRulesComparesDraftWithLatestRelease(t *testing.T) {
	for _, withRelease := range []bool{false, true} {
		handler, mock, _ := notificationTestHandler(t)
		releases := sqlmock.NewRows([]string{"version", "rules", "rules_yaml"})
		if withRelease {
			releases.AddRow("latest", []byte(`[{"id":"same","group":"infra","interval_seconds":30,"enabled":false},{"id":"changed","group":"infra","interval_seconds":30,"enabled":true}]`), "groups: []")
		}
		mock.ExpectQuery("GetActiveManagedAlertRelease").WillReturnRows(releases)
		mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).
			AddRow([]byte(`{"groups":[{"id":"g","name":"infra","interval_seconds":30}],"rules":[{"id":"same","enabled":false,"group":"infra"},{"id":"changed","enabled":false,"group":"infra"},{"id":"new","enabled":true,"group":"infra"}]}`)))
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/monitor/alert-rules/", nil)
		handler.ManagedAlertRules(c)

		var payload struct {
			Code int
			Data struct {
				Groups  []managedAlertGroup
				Results []struct {
					ID                string
					PublicationStatus string `json:"publication_status"`
				}
			}
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil || payload.Code != 200 || len(payload.Data.Results) != 3 || len(payload.Data.Groups) != 1 {
			t.Fatalf("unexpected list response: %s", recorder.Body.String())
		}
		want := map[string]string{"same": "unpublished", "changed": "unpublished", "new": "unpublished"}
		if withRelease {
			want["same"], want["changed"] = "published", "modified"
		}
		for _, row := range payload.Data.Results {
			if row.PublicationStatus != want[row.ID] {
				t.Errorf("rule %s: got %q, want %q", row.ID, row.PublicationStatus, want[row.ID])
			}
			delete(want, row.ID)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSaveManagedRuleRequiresDryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VMALERT_STORE_DIR", dir)
	for _, tc := range []struct {
		name, id, message string
		evaluatorStatus   int
		wantCode          int
		switchOnly        bool
	}{
		{name: "create success", evaluatorStatus: 204, wantCode: 200},
		{name: "edit success", id: "existing", evaluatorStatus: 204, wantCode: 200},
		{name: "create rejected", evaluatorStatus: 422, wantCode: 400, message: "unexpected token"},
		{name: "edit rejected", id: "existing", evaluatorStatus: 422, wantCode: 400, message: "unexpected token"},
		{name: "switch saves only status", id: "existing", switchOnly: true, evaluatorStatus: 204, wantCode: 200},
		{name: "switch rejected", id: "existing", switchOnly: true, evaluatorStatus: 422, wantCode: 400, message: "unexpected token"},
		{name: "offline", wantCode: 502, message: "评估器已运行"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked := make(chan struct{}, 1)
			if tc.evaluatorStatus != 0 {
				listener, err := net.Listen("unix", filepath.Join(dir, "validate.sock"))
				if err != nil {
					t.Fatal(err)
				}
				server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					draft, err := io.ReadAll(r.Body)
					if err != nil || r.Method != http.MethodPost || r.URL.Path != "/validate" || !bytes.Contains(draft, []byte("up == 0")) {
						t.Errorf("unexpected dry run request: %s %s %s (%v)", r.Method, r.URL.Path, draft, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					checked <- struct{}{}
					w.WriteHeader(tc.evaluatorStatus)
					if tc.evaluatorStatus == http.StatusUnprocessableEntity {
						fmt.Fprint(w, "unexpected token")
					}
				})}
				done := make(chan error, 1)
				go func() { done <- server.Serve(listener) }()
				t.Cleanup(func() {
					server.Close()
					if err := <-done; !errors.Is(err, http.ErrServerClosed) {
						t.Errorf("serve test evaluator: %v", err)
					}
				})
			}
			handler, mock, _ := notificationTestHandler(t)
			stored := []byte(`{"groups":[{"id":"g","name":"infra","interval_seconds":30}],"rules":[]}`)
			if tc.id != "" {
				stored = []byte(`{"groups":[{"id":"g","name":"infra","interval_seconds":30}],"rules":[{"id":"existing","name":"HostDown","group":"infra","expression":"up == 0","severity":"warning","description":"keep me","enabled":true}]}`)
			}
			mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(stored))
			if tc.wantCode == http.StatusOK {
				mock.ExpectBegin()
				mock.ExpectQuery("LockManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(stored))
				update := mock.ExpectExec("UpdateManagedAlertDraft")
				if tc.switchOnly {
					update.WithArgs(managedDraftArgument(func(draft managedAlertDraft) bool {
						return len(draft.Rules) == 1 && reflect.DeepEqual(draft.Rules[0], managedRule{
							ID: "existing", Name: "HostDown", Group: "infra", Expression: "up == 0",
							Severity: "warning", Description: "keep me", IntervalSeconds: 30,
						})
					}))
				}
				update.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/monitor/alert-rules/", strings.NewReader(
				`{"name":"HostDown","group":"infra","expression":"up == 0","interval_seconds":999,"severity":"warning","enabled":false}`))
			if tc.id != "" {
				c.Request.Method = http.MethodPatch
				c.AddParam("id", tc.id)
			}
			if tc.switchOnly {
				c.Request = httptest.NewRequest(http.MethodPatch, "/monitor/alert-rules/existing/enabled/", strings.NewReader(`{"enabled":false}`))
				handler.SetManagedAlertRuleEnabled(c)
			} else {
				handler.SaveManagedAlertRule(c)
			}

			var body struct {
				Code int
				Msg  string
				Data *managedRule
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK || body.Code != tc.wantCode {
				t.Fatalf("unexpected save response: %d %s", recorder.Code, recorder.Body.String())
			}
			if tc.evaluatorStatus != 0 && len(checked) != 1 {
				t.Fatal("expected exactly one dry run")
			}
			if tc.wantCode == http.StatusOK {
				if body.Data == nil || body.Data.Enabled || (!tc.switchOnly && (body.Data.IntervalSeconds != 30 || body.Data.ID == "" || (tc.id != "" && body.Data.ID != tc.id))) {
					t.Fatalf("save did not preserve the disabled draft, group interval, and identity: %s", recorder.Body.String())
				}
			} else if body.Data != nil || !strings.Contains(body.Msg, tc.message) {
				t.Fatalf("expected actionable error without a saved draft: %s", recorder.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPublishManagedAlertRulesRequiresReachableEvaluator(t *testing.T) {
	for _, tc := range []struct {
		name       string
		httpStatus int
		wantCode   int
	}{
		{name: "offline", wantCode: http.StatusBadGateway},
		{name: "upstream error", httpStatus: http.StatusServiceUnavailable, wantCode: http.StatusBadGateway},
		{name: "online", httpStatus: http.StatusOK, wantCode: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/rules" {
					t.Errorf("unexpected evaluator request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(tc.httpStatus)
				fmt.Fprint(w, `{"status":"success","data":{"groups":[]}}`)
			}))
			defer server.Close()
			if tc.httpStatus == 0 {
				server.Close()
			}
			t.Setenv("VMALERT_READ_URL", server.URL)
			handler, mock, _ := notificationTestHandler(t)
			handler.client = server.Client()
			draft := []byte(`{"rules":[],"groups":[]}`)
			mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(draft))
			if tc.wantCode == http.StatusOK {
				mock.ExpectBegin()
				mock.ExpectQuery("LockManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(draft))
				mock.ExpectExec("CreateManagedAlertRelease").WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			}

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/monitor/alert-rules/publish/", nil)
			handler.PublishManagedAlertRules(c)

			var body struct {
				Code int
				Msg  string
				Data *struct{ Version string }
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK || body.Code != tc.wantCode {
				t.Fatalf("unexpected publish response: %d %s", recorder.Code, recorder.Body.String())
			}
			if tc.wantCode == http.StatusOK {
				if body.Data == nil || body.Data.Version == "" {
					t.Fatalf("expected committed version: %s", recorder.Body.String())
				}
			} else if body.Data != nil || !strings.Contains(body.Msg, "发布未执行") {
				t.Fatalf("expected explicit evaluator failure without a version: %s", recorder.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUploadVmalertRejectsOversizeRequestWithLimitMessage(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/monitor/vmalert/upload/", nil)
	request.ContentLength = vmalert.MaxArchive + 2<<20
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = request
	new(Handler).UploadVmalert(c)
	var body response.Envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Code != http.StatusRequestEntityTooLarge ||
		!strings.Contains(body.Msg, "192 MiB") {
		t.Fatalf("expected upload size error: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestUploadVmalertReportsStorageConfigurationAndWriteFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, dir, message string }{
		{"relative path", "relative/path", "私有目录的绝对路径"},
		{"path is a file", dir, "目录权限和可用空间"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VMALERT_STORE_DIR", tc.dir)
			var content bytes.Buffer
			writer := multipart.NewWriter(&content)
			if _, err := writer.CreateFormFile("file", "vmutils.tar.gz"); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/monitor/vmalert/upload/", &content)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			new(Handler).UploadVmalert(c)
			var body response.Envelope
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil ||
				body.Code != http.StatusServiceUnavailable || !strings.Contains(body.Msg, tc.message) {
				t.Fatalf("expected actionable storage error: %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestUploadOfficialVmutilsArchive(t *testing.T) {
	path := os.Getenv("VMALERT_SMOKE_ARCHIVE")
	if path == "" {
		t.Skip("set VMALERT_SMOKE_ARCHIVE to test the official upload")
	}
	dir := t.TempDir()
	t.Setenv("VMALERT_STORE_DIR", dir)
	archive, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	info, err := archive.Stat()
	if err != nil {
		t.Fatal(err)
	}
	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	if _, err := writer.CreateFormFile("file", filepath.Base(path)); err != nil {
		t.Fatal(err)
	}
	prefix := envelope.String()
	envelope.Reset()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/monitor/vmalert/upload/",
		io.MultiReader(strings.NewReader(prefix), archive, &envelope))
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.ContentLength = int64(len(prefix)+envelope.Len()) + info.Size()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = request
	new(Handler).UploadVmalert(c)
	var body struct {
		Code int
		Data struct{ Digest string }
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK ||
		body.Code != 200 || body.Data.Digest == "" {
		t.Fatalf("official upload rejected: %d %s", recorder.Code, recorder.Body.String())
	}
	binary, err := os.ReadFile(filepath.Join(dir, body.Data.Digest))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(binary)) != body.Data.Digest {
		t.Fatal("stored binary does not match the returned digest")
	}
	if _, err := os.Stat(filepath.Join(dir, "requested")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("upload must not activate the binary: %v", err)
	}
}

func TestManagedAlertRuntimeDistinguishesConfigurationFromInactive(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  string
		code int
	}{
		{name: "relative", dir: "relative/path", code: http.StatusServiceUnavailable},
		{name: "not yet enabled", dir: t.TempDir(), code: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VMALERT_STORE_DIR", tc.dir)
			handler, mock, _ := notificationTestHandler(t)
			if tc.code == http.StatusOK {
				mock.ExpectQuery("GetActiveManagedAlertRelease").WillReturnRows(sqlmock.NewRows([]string{"version", "rules", "rules_yaml"}))
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/monitor/vmalert/status/", nil)
			handler.ManagedAlertRuntime(c)

			var body response.Envelope
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusOK || body.Code != tc.code {
				t.Fatalf("unexpected status response: %d %s", recorder.Code, recorder.Body.String())
			}
			if tc.code == http.StatusServiceUnavailable && (!strings.Contains(body.Msg, "VMALERT_STORE_DIR") || body.Data != nil) {
				t.Fatalf("expected actionable configuration failure: %s", recorder.Body.String())
			}
			if tc.code == http.StatusOK {
				var status struct {
					Data struct {
						Process vmalert.RuntimeStatus `json:"process"`
					}
				}
				if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil ||
					status.Data.Process.StoreDir != tc.dir || status.Data.Process.Requested != "" {
					t.Fatalf("expected effective store path and no requested version: %s", recorder.Body.String())
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestManagedRuleFeedRequiresMachineTokenAndGET(t *testing.T) {
	handler, mock, _ := notificationTestHandler(t)
	token := "test-token-for-managed-rule-feed-only"
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VMALERT_NOTIFIER_TOKEN_FILE", path)
	engine := gin.New()
	engine.GET("/rules.yaml", handler.AuthenticateVmalert, handler.ManagedAlertRuleFeed)
	request := func(method, authorization string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/rules.yaml", nil)
		req.Header.Set("Authorization", authorization)
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	if out := request(http.MethodGet, "Bearer wrong"); out.Code != http.StatusForbidden {
		t.Fatalf("bad token returned %d", out.Code)
	}
	if out := request(http.MethodPost, "Bearer "+token); out.Code != http.StatusNotFound {
		t.Fatalf("POST unexpectedly accepts rule retrieval: %d", out.Code)
	}
	const snapshot = "groups: []\n"
	mock.ExpectQuery("GetActiveManagedAlertRelease").
		WillReturnRows(sqlmock.NewRows([]string{"version", "rules", "rules_yaml"}).AddRow("current", []byte("[]"), snapshot))
	mock.ExpectQuery("GetConfigValueByKey").WithArgs("monitor.prometheus.base_url").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("http://prometheus.example:9090/"))
	if out := request(http.MethodGet, "Bearer "+token); out.Code != http.StatusOK ||
		out.Body.String() != snapshot || out.Header().Get("Cache-Control") != "no-store" ||
		out.Header().Get(vmalert.DatasourceURLHeader) != "http://prometheus.example:9090" {
		t.Fatalf("unexpected authenticated feed: %d %q", out.Code, out.Body.String())
	}
	mock.ExpectQuery("GetActiveManagedAlertRelease").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("GetConfigValueByKey").WithArgs("monitor.prometheus.base_url").WillReturnError(sql.ErrNoRows)
	if out := request(http.MethodGet, "Bearer "+token); out.Code != http.StatusOK ||
		out.Body.String() != snapshot || out.Header().Get(vmalert.DatasourceURLHeader) != defaultPrometheusBaseURL {
		t.Fatalf("unexpected initial feed without a release: %d %q", out.Code, out.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVmalertRecoveryDoesNotCloseNewerOccurrence(t *testing.T) {
	const id = "017c7589-589d-44c3-8dd9-7ae5bcb54209"
	const release = "ca27cc80-394b-4b6f-9d79-b5f19935c0e0"
	for _, late := range []bool{false, true} {
		name := "current"
		if late {
			name = "older"
		}
		t.Run(name, func(t *testing.T) {
			handler, mock, _ := notificationTestHandler(t)
			start := time.Now().UTC().Truncate(time.Microsecond).Add(-3 * time.Minute)
			end := start.Add(time.Minute)
			openStart := start
			if late {
				openStart = end.Add(time.Minute)
			}
			labels := map[string]any{"alertname": "HostDown", managedRuleID: id}
			published, err := json.Marshal([]managedRule{{ID: id, Name: "HostDown", Group: "infra", Enabled: true}})
			if err != nil {
				t.Fatal(err)
			}
			input, err := json.Marshal([]webhookAlert{{
				Labels: labels, Annotations: map[string]any{managedVersion: release},
				StartsAt: start.Format(time.RFC3339Nano), EndsAt: end.Format(time.RFC3339Nano),
			}})
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("GetManagedAlertReleaseRules").WithArgs(release).
				WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(published))
			mock.ExpectBegin()
			mock.ExpectQuery("GetOpenFiringAlertForUpdate").WithArgs(alertFingerprint(labels)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "rule_group", "rule_snapshot", "started_at"}).
					AddRow(7, "infra", []byte(`{"query":"up == 0"}`), openStart))
			want := 0
			if !late {
				mock.ExpectExec("ResolveAlertHistoryFromWebhook").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("RecordNotificationIntent").WithArgs(7, "resolved").WillReturnResult(sqlmock.NewResult(0, 1))
				want = 1
			}
			mock.ExpectCommit()
			if !late {
				expectCount(mock, "CountFiringMaintenanceDecisions", 7, 0)
				expectPolicyMediaMiss(mock)
				mock.ExpectExec("CompleteNotificationIntent").WithArgs(7, "resolved").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(string(input)))
			c.Request.Header.Set("Content-Type", "application/json")
			handler.VmalertWebhook(c)
			var data struct{ Resolved int }
			if err := json.Unmarshal(out.Body.Bytes(), &data); err != nil || out.Code != http.StatusOK || data.Resolved != want {
				t.Fatalf("unexpected ingest response: %d %s", out.Code, out.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRenderManagedReleasePreservesIdentityAndExcludesDisabledRules(t *testing.T) {
	rules := []managedRule{
		{ID: "stable", Name: "HostDown", Group: "infra", Expression: "up == 0", ForSeconds: 60, IntervalSeconds: 30,
			Severity: "warning", Summary: "实例 {{ $labels.instance }} 当前值 {{ $value }}",
			Description: `当前值 {{ printf "%.2f" $value }}（{{ $labels.job }}）`, Enabled: true},
		{ID: "disabled", Name: "Other", Enabled: false},
	}
	raw, err := renderManagedRules(rules, "release")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Groups []struct {
			Rules []struct {
				Expr        string
				Labels      map[string]string
				Annotations map[string]string
			}
		}
	}
	if err := yaml.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Groups) != 1 || len(snapshot.Groups[0].Rules) != 1 {
		t.Fatalf("unexpected snapshot: %s", raw)
	}
	rule := snapshot.Groups[0].Rules[0]
	if rule.Expr != "up == 0" || rule.Labels[managedRuleID] != "stable" ||
		rule.Labels[managedVersion] != "" || rule.Annotations[managedVersion] != "release" {
		t.Fatalf("incorrect stable labels or release annotations: %s", raw)
	}
	snapshotAnnotations := rules[0].snapshot().Annotations
	if rule.Annotations["summary"] != rules[0].Summary || rule.Annotations["description"] != rules[0].Description ||
		snapshotAnnotations["summary"] != rules[0].Summary || snapshotAnnotations["description"] != rules[0].Description {
		t.Fatalf("expected annotation templates in release YAML and rule snapshot: %s (%v)", raw, snapshotAnnotations)
	}
	rules[1] = rules[0]
	rules[1].Name = "Different"
	rules[1].IntervalSeconds = 120
	if _, err := renderManagedRules(rules, "release"); err == nil {
		t.Fatal("expected conflicting group intervals to fail")
	}
}

func TestRenderManagedRuleUsesConfiguredDurationInAnnotations(t *testing.T) {
	rule := managedRule{
		ID: "stable", Name: "HostDown", Group: "infra", Expression: "up == 0", IntervalSeconds: 30,
		Severity: "warning", Summary: "{{ $labels.instance }} 持续 {{ $for }}",
		Description: `当前值 {{ printf "%.2f" $value }}，持续 {{$for}}`, Enabled: true,
	}
	for _, tc := range []struct {
		seconds int
		yamlFor string
		text    string
	}{{300, "300s", "5 分钟"}, {3661, "3661s", "1 小时 1 分钟 1 秒"}, {0, "0s", "0 秒"}} {
		rule.ForSeconds = tc.seconds
		raw, err := renderManagedRules([]managedRule{rule}, "release")
		if err != nil {
			t.Fatal(err)
		}
		var release struct {
			Groups []struct {
				Rules []struct {
					For         string
					Annotations map[string]string
				}
			}
		}
		if err := yaml.Unmarshal(raw, &release); err != nil {
			t.Fatal(err)
		}
		rendered := release.Groups[0].Rules[0]
		if rendered.For != tc.yamlFor || rendered.Annotations["summary"] != "{{ $labels.instance }} 持续 "+tc.text ||
			rendered.Annotations["description"] != `当前值 {{ printf "%.2f" $value }}，持续 `+tc.text {
			t.Fatalf("unexpected YAML for %d seconds: %s", tc.seconds, raw)
		}
	}
	snapshot := rule.snapshot().Annotations
	if snapshot["summary"] != rule.Summary || snapshot["description"] != rule.Description {
		t.Fatalf("snapshot did not preserve the duration placeholder: %v", snapshot)
	}
}

func TestManagedRuleRejectsUnsupportedAnnotationActions(t *testing.T) {
	rule := managedRule{Name: "HostDown", Group: "infra", Expression: "up == 0", IntervalSeconds: 30, Severity: "warning"}
	for _, action := range []string{
		`{{ query "up" }}`, `{{ $labels.instance | printf "%s" }}`,
		`{{ if $labels.instance }}online{{ end }}`, `{{{ $labels.instance }}`, `{{ $labels.instance`,
		`{{ printf \"%.2f\" $value }}`, `{{ printf "%.10f" $value }}`, `{{ printf "%1000000.2f" $value }}`,
		`{{ printf "%s" $value }}`, `{{ printf "%.2f" $labels.instance }}`, `{{ printf "%.2f" $value | printf "%s" }}`,
		`{{ $for | printf "%s" }}`,
	} {
		rule.Summary = action
		if err := validateManagedRule(rule); err == nil || !strings.Contains(err.Error(), "摘要") {
			t.Errorf("summary %q must be rejected, got %v", action, err)
		}
		rule.Summary, rule.Description = "plain", action
		if err := validateManagedRule(rule); err == nil || !strings.Contains(err.Error(), "描述") {
			t.Errorf("description %q must be rejected, got %v", action, err)
		}
		rule.Description = ""
	}
}

func TestMatchesManagedReleaseRejectsOldIncompleteAndMalformedSnapshots(t *testing.T) {
	rules := []managedRule{{ID: "stable", Group: "infra", Enabled: true}}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"groups":[{"name":"infra","rules":[{"labels":{"djadmin_rule_id":"stable"},"annotations":{"djadmin_release":"next"}}]}]}`, true},
		{`{"groups":[{"name":"infra","rules":[{"labels":{"djadmin_rule_id":"stable"},"annotations":{"djadmin_release":"previous"}}]}]}`, false},
		{`{"groups":[]}`, false},
		{`{}`, false},
	} {
		if got := matchesManagedRelease([]byte(tc.raw), rules, "next"); got != tc.want {
			t.Fatalf("matchesManagedRelease(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
