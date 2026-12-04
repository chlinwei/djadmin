package logcollect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/agent/pb"
	db "autoadmin/internal/platform/database/generated"
	"autoadmin/internal/shared/apperror"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func sshLoginTestElasticsearch(t *testing.T) string {
	t.Helper()
	endpoint := os.Getenv("SSH_LOGIN_TEST_ELASTICSEARCH")
	if endpoint == "" {
		t.Skip("set SSH_LOGIN_TEST_ELASTICSEARCH to a disposable loopback Elasticsearch")
	}
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "http" || target.Hostname() != "127.0.0.1" ||
		target.User != nil || target.Path != "" || target.RawQuery != "" || target.Fragment != "" {
		t.Fatal("only a disposable loopback HTTP Elasticsearch endpoint is permitted")
	}
	return endpoint
}

func TestSSHLoginParserOnElasticsearch(t *testing.T) {
	endpoint := sshLoginTestElasticsearch(t)
	input := []string{
		"2026-12-03T07:54:02.123+08:00 server sshd-session[245]: Accepted publickey for alice from 2001:db8::1 port 1234 ssh2: ED25519 SHA256:sample",
		"Dec  3 07:54:02 server sshd: Accepted password for bob from 192.0.2.1 port 2345 ssh2",
		"Dec  3 07:54:02 server sshd[245]: Failed password for bob from 192.0.2.1 port 2345 ssh2",
		"Dec  3 07:54:02 server CRON[245]: pam_unix(cron:session): session closed for user root",
	}
	docs := make([]gin.H, 0, len(input))
	for _, line := range input {
		docs = append(docs, gin.H{"_source": gin.H{"message": line, "djadmin_ssh_host_id": "172",
			"tags": []string{"preserve_original_event"}, "event": gin.H{"timezone": "+08:00"}}})
	}
	pipeline, err := readSSHLoginOfficialPipeline(sshLoginOfficialAsset)
	if err != nil {
		t.Fatal(err)
	}
	pipeline["processors"] = append(pipeline["processors"].([]any), sshLoginFilterPipeline()["processors"].([]gin.H)[0])
	raw, err := (&Handler{}).elasticsearchRequestRaw(t.Context(), elasticsearchCluster{Hosts: endpoint, Timeout: 5},
		http.MethodPost, "_ingest/pipeline/_simulate", gin.H{"pipeline": pipeline, "docs": docs})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Docs []struct {
			Doc *struct {
				Source map[string]any `json:"_source"`
			} `json:"doc"`
			Error json.RawMessage `json:"error"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Docs) != len(input) {
		t.Fatalf("unexpected simulation result: %s (%v)", raw, err)
	}
	for i, want := range []struct{ user, ip, method, utcSuffix, outcome string }{
		{"alice", "2001:db8::1", "publickey", "T23:54:02.123Z", "success"},
		{"bob", "192.0.2.1", "password", "T23:54:02.000Z", "success"},
		{"bob", "192.0.2.1", "password", "T23:54:02.000Z", "failure"},
	} {
		if result.Docs[i].Doc == nil {
			t.Fatalf("login %d was dropped: %s", i, raw)
		}
		src := result.Docs[i].Doc.Source
		event, _ := src["event"].(map[string]any)
		user, _ := src["user"].(map[string]any)
		source, _ := src["source"].(map[string]any)
		system, _ := src["system"].(map[string]any)
		auth, _ := system["auth"].(map[string]any)
		ssh, _ := auth["ssh"].(map[string]any)
		ts, parseErr := time.Parse(time.RFC3339Nano, fmt.Sprint(src["@timestamp"]))
		if event["action"] != "ssh_login" || event["outcome"] != want.outcome || event["original"] != input[i] ||
			user["name"] != want.user || source["ip"] != want.ip || ssh["method"] != want.method ||
			parseErr != nil || ts.UTC().Format("T15:04:05.000Z") != want.utcSuffix {
			t.Fatalf("unexpected parsed login %d: %s", i, raw)
		}
	}
	if invalid := result.Docs[3]; invalid.Doc != nil || len(invalid.Error) != 0 {
		t.Fatalf("unrelated auth records must be dropped: %s", raw)
	}
}

func TestSSHLoginFilebeatWritesToElasticsearchDataStream(t *testing.T) {
	endpoint := sshLoginTestElasticsearch(t)
	filebeat := os.Getenv("DJ_AGENT_TEST_FILEBEAT")
	if filebeat == "" {
		t.Skip("set DJ_AGENT_TEST_FILEBEAT for end-to-end publishing")
	}
	prefix := fmt.Sprintf("ssh-login-test-%d", time.Now().UnixNano())
	stream := prefix + "-ssh-login-t4"
	cluster := elasticsearchCluster{Hosts: endpoint, IndexPrefix: prefix, Timeout: 5}
	handler := &Handler{}
	tier := retentionTierRow{Code: "test", RetentionValue: 1, RetentionUnit: "d"}
	if err := handler.ensureSSHLoginStream(t.Context(), cluster, stream, 4, tier); err != nil {
		t.Fatal(err)
	}
	if err := handler.ensureSSHLoginStream(t.Context(), cluster, stream, 4, tier); err != nil {
		t.Fatalf("reconfigure existing stream: %v", err)
	}

	root := t.TempDir()
	logPath, configPath := filepath.Join(root, "auth.log"), filepath.Join(root, "filebeat.yml")
	log := "Dec  3 07:54:02 server sshd[245]: Accepted password for alice from 192.0.2.1 port 2345 ssh2\n" +
		"Dec  3 07:54:02 server sshd[245]: Failed password for bob from 192.0.2.1 port 2345 ssh2\n" +
		"Dec  3 07:54:02 server sshd[245]: Invalid user carol from 192.0.2.1 port 2345\n" +
		"Dec  3 07:54:02 server CRON[245]: pam_unix(cron:session): session closed for user root\n"
	config := fmt.Sprintf(`filebeat.modules:
  - module: system
    auth:
      enabled: true
      var.paths: [%q]
      var.tags: [preserve_original_event]
      input:
        index: %q
        close_eof: true
        fields_under_root: true
        fields:
          djadmin_ssh_host_id: "172"
setup.template.enabled: false
setup.ilm.enabled: false
queue.mem.flush.timeout: 1s
output.elasticsearch:
  hosts: [%q]
`, logPath, stream, endpoint)
	for path, content := range map[string]string{logPath: log, configPath: config} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filebeat, "-e", "--path.home", filepath.Dir(filebeat),
		"--path.data", filepath.Join(root, "data"), "-c", configPath, "--once")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Filebeat did not finish publishing: %v\n%s", err, out)
	}
	if _, err := handler.elasticsearchRequestRaw(t.Context(), cluster, http.MethodPost, stream+"/_refresh", nil); err != nil {
		t.Fatal(err)
	}
	raw, err := handler.elasticsearchRequestRaw(t.Context(), cluster, http.MethodGet, stream+"/_search", nil)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Hits struct {
			Hits []struct {
				Source struct {
					Host  string `json:"djadmin_ssh_host_id"`
					User  struct{ Name string }
					Event struct{ Outcome string }
				} `json:"_source"`
			}
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Hits.Hits) != 3 {
		t.Fatalf("want exactly three SSH events: %s (%v)\n%s", raw, err, out)
	}
	want := map[string]string{"alice": "success", "bob": "failure", "carol": "failure"}
	for _, hit := range result.Hits.Hits {
		src := hit.Source
		if src.Host != "172" || want[src.User.Name] != src.Event.Outcome || src.Event.Outcome == "" {
			t.Fatalf("unexpected SSH event: %s", raw)
		}
		delete(want, src.User.Name)
	}
}

func expectSSHLoginSettingsHost(mock sqlmock.Sqlmock, enabled, applied bool) {
	now := time.Now()
	mock.ExpectQuery("GetHost :one").WithArgs(8).WillReturnRows(sqlmock.NewRows([]string{
		"id", "create_time", "update_time", "remark", "status", "instance_id", "ip", "is_deleted_in_cloud",
		"cloud_account_id", "group_id", "instance_name", "collect_status", "collect_message", "collect_time",
		"agent_online", "agent_online_time", "webssh_default_username", "webssh_login_users", "environment_id",
		"group_name", "environment_name",
	}).AddRow(8, now, now, nil, "", nil, nil, false, nil, nil, "node", "", "", nil, false, nil, "", "", nil, "", ""))
	mock.ExpectQuery("ListSSHLoginTiers").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("GetSSHLoginSetting").WithArgs(8).WillReturnRows(sqlmock.NewRows([]string{
		"host_id", "protected_host_id", "cluster_id", "index_prefix", "source", "tier_id", "enabled", "applied", "pending_until",
	}).AddRow(8, 8, 1, "logs", "module", 3, enabled, applied, 0))
}

func TestSSHLoginEnableSkipsConfirmedHostWithoutAgent(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	expectSSHLoginSettingsHost(mock, true, true)
	router := gin.New()
	router.POST("/hosts/:hostId/enable/", (&Handler{db: pool}).EnableSSHLoginIfNotEnabled)
	req := httptest.NewRequest(http.MethodPost, "/hosts/8/enable/", strings.NewReader(`{"tier_id":9}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	for _, field := range []string{`"code":200`, `"skipped":true`, `"source":"module"`, `"tier_id":3`} {
		if !strings.Contains(rec.Body.String(), field) {
			t.Fatalf("want %s in response, got %s", field, rec.Body.String())
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHLoginDisableRequiresAgentOnlyIfNotConfirmedOff(t *testing.T) {
	pool, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	enabled := false
	handler := &Handler{db: pool}
	expectSSHLoginSettingsHost(mock, false, true)
	setting, _, err := handler.setSSHLoginSettings(t.Context(), 8, sshLoginSettingInput{Enabled: &enabled})
	if err != nil || setting.Enabled || !setting.Applied || setting.TierID != 3 {
		t.Fatalf("confirmed stop should succeed offline and retain the tier: %+v, %v", setting, err)
	}
	expectSSHLoginSettingsHost(mock, false, false)
	if _, _, err := handler.setSSHLoginSettings(t.Context(), 8, sshLoginSettingInput{Enabled: &enabled}); err == nil ||
		!strings.Contains(err.Error(), "Agent 未连接") {
		t.Fatalf("unconfirmed stop still requires an Agent receipt: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHLoginLegacyCollectorRequiresExplicitStop(t *testing.T) {
	legacy := db.SshLoginSetting{Enabled: true, Applied: true, Source: "auto"}
	enabled := true
	for _, batch := range []bool{false, true} {
		err := sshLoginEnablePrecondition(legacy, sshLoginSettingInput{Enabled: &enabled, skipEnabled: batch})
		if err == nil || !strings.Contains(err.Error(), "请先停用旧版") {
			t.Fatalf("legacy collector enable must explain how to switch (batch=%v): %v", batch, err)
		}
	}
	enabled = false
	if err := sshLoginEnablePrecondition(legacy, sshLoginSettingInput{Enabled: &enabled}); err != nil {
		t.Fatalf("must allow disabling legacy capture: %v", err)
	}
}

type sshLoginReceiptGateway struct {
	dispatch func(*pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error)
}

func (gateway sshLoginReceiptGateway) ReadySessionGenerations() map[string]uint64 {
	return map[string]uint64{"node": 1}
}

func (gateway sshLoginReceiptGateway) ExecuteOnSession(_ context.Context, instance string, generation uint64, job *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
	if instance != "node" || generation != 1 {
		return nil, errors.New("unexpected Agent session")
	}
	return gateway.dispatch(job)
}

func TestSSHLoginConfigRequiresExplicitAgentReceipt(t *testing.T) {
	for _, tt := range []struct {
		name, status, data, agentError, wantError string
	}{
		{name: "confirmed", status: "success", data: `{"version":2,"ssh_login_configured":true}`},
		{name: "old collector receipt", status: "success", data: `{"version":1,"ssh_login_configured":true}`, wantError: "未收到有效登录采集回执"},
		{name: "success without receipt", status: "success", data: `{}`, wantError: "未收到有效登录采集回执"},
		{name: "agent rejection", status: "failed", agentError: "Filebeat configuration differs", wantError: "Filebeat configuration differs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := sshLoginReceiptGateway{dispatch: func(req *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
				if req.Action != "configure_ssh_login_archive" || req.Type != "custom" ||
					!strings.Contains(req.ParamsJson, `"stream":"logs-ssh-login-t3"`) {
					t.Fatalf("unexpected Agent command: %+v", req)
				}

				return &pb.AutomationExecuteResponse{Status: tt.status, ResultDataJson: tt.data, ErrorMessage: tt.agentError}, nil
			}}
			err := dispatchSSHLoginSetting(context.Background(), gateway, "node", 1, sshLoginAgentInput{HostID: "8", Stream: "logs-ssh-login-t3"})
			if tt.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if appError, ok := apperror.As(err); !ok || !strings.Contains(appError.Message(), tt.wantError) {
				t.Fatalf("wanted visible failure %q, got %v", tt.wantError, err)
			}
		})
	}
}

func TestSSHLoginReceiptTimeoutLeavesOutcomeUnconfirmed(t *testing.T) {
	gateway := sshLoginReceiptGateway{dispatch: func(req *pb.AutomationExecuteRequest) (*pb.AutomationExecuteResponse, error) {
		if got := time.Duration(req.TimeoutSeconds) * time.Second; got != 30*time.Second {
			t.Fatalf("unexpected Agent execution budget: %s", got)
		}
		return nil, context.DeadlineExceeded
	}}
	err := dispatchSSHLoginSetting(t.Context(), gateway, "node", 1, sshLoginAgentInput{HostID: "778"})
	appErr, ok := apperror.As(err)
	if !ok || appErr.Code() != 504 || !strings.Contains(appErr.Message(), "结果未确认") ||
		!errors.Is(err, context.DeadlineExceeded) || !strings.Contains(errors.Unwrap(err).Error(), "ssh-login-778-") {
		t.Fatalf("lost timeout status or diagnostic context: %v", err)
	}
}

func TestSSHLoginProvisionReusesPlatformInstalledOfficialParser(t *testing.T) {
	const stream = "logs-ssh-login-t3"
	for _, forbid := range []bool{false, true} {
		t.Run(map[bool]string{false: "installs", true: "requires write permission"}[forbid], func(t *testing.T) {
			hasPipeline, hasStream := false, false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/_data_stream/"+stream:
					if !hasStream {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"data_streams":[{"name":%q,"template":%q}]}`, stream, stream+"-template")
				case r.Method == http.MethodGet && r.URL.Path == "/_index_template/"+stream+"-template":
					http.NotFound(w, r)
				case r.Method == http.MethodGet && r.URL.Path == "/_ingest/pipeline/"+sshLoginOfficialPipeline:
					fmt.Fprint(w, `{}`)
				case r.Method == http.MethodPut && r.URL.Path == "/_ingest/pipeline/"+stream+"-ssh-only":
					var body struct{ Processors []map[string]json.RawMessage }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if len(body.Processors) != 1 || body.Processors[0]["drop"] == nil {
						t.Error("final pipeline should filter, not parse")
					}
					if forbid {
						http.Error(w, "forbidden", http.StatusForbidden)
						return
					}
					hasPipeline = true
					fmt.Fprint(w, `{"acknowledged":true}`)
				case r.Method == http.MethodPut && hasPipeline &&
					(strings.HasPrefix(r.URL.Path, "/_ilm/policy/") || r.URL.Path == "/_index_template/"+stream+"-template" || r.URL.Path == "/_data_stream/"+stream):
					hasStream = r.URL.Path == "/_data_stream/"+stream
					fmt.Fprint(w, `{"acknowledged":true}`)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			handler := &Handler{}
			err := handler.ensureSSHLoginStream(context.Background(), elasticsearchCluster{Hosts: server.URL, IndexPrefix: "logs", Timeout: 1},
				stream, 3, retentionTierRow{Code: "3d", RetentionValue: 3, RetentionUnit: "d"})
			if forbid {
				if appError, ok := apperror.As(err); !ok || !strings.Contains(appError.Message(), "无权自动配置") {
					t.Fatalf("want actionable permission error, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
