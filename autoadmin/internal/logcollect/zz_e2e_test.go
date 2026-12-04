package logcollect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/assets"
	"autoadmin/internal/shared/apperror"
	"autoadmin/internal/shared/auditevent"

	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
)

func auditArchiveSmokeHandler(t *testing.T) *Handler {
	t.Helper()
	dsn := envValue("MYSQL_DSN")
	if dsn == "" {
		t.Fatal("configured MYSQL_DSN is required")
	}
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("cannot open configured database")
	}
	t.Cleanup(func() { _ = pool.Close() })
	secrets, err := assets.NewSecretEncryptor(envValue("ASSETS_CREDENTIAL_ENCRYPTION_KEY"), envValue("JWT_SECRET"))
	if err != nil {
		t.Fatal("cannot initialize configured credential decryption")
	}
	return &Handler{db: pool, secrets: secrets}
}

func TestE2ERuleAuditArchiveIngest(t *testing.T) {
	smokeURL := os.Getenv("AUDIT_ARCHIVE_ES_SMOKE_URL")
	if smokeURL == "" && os.Getenv("AUDIT_ARCHIVE_ES_SMOKE") != "1" {
		t.Skip("set AUDIT_ARCHIVE_ES_SMOKE_URL for a disposable cluster, or AUDIT_ARCHIVE_ES_SMOKE=1 to simulate on a configured cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var handler *Handler
	var cluster elasticsearchCluster
	if smokeURL != "" {
		handler, cluster = &Handler{}, elasticsearchCluster{Hosts: smokeURL}
		if err := handler.ensureRuleAuditOfficialPipelines(ctx, cluster); err != nil {
			t.Fatal(err)
		}
	} else {
		handler = auditArchiveSmokeHandler(t)
		var err error
		cluster, err = handler.defaultElasticsearchCluster(ctx)
		if err != nil {
			t.Fatal("cannot load configured Elasticsearch cluster")
		}
	}
	const event = "1796203743.403:12"
	const syscall = "node=local type=SYSCALL msg=audit(" + event + "):"
	const path = "\nnode=local type=PATH msg=audit(" + event + `): item=0 name="/example" nametype=NORMAL`
	const key = `key="` + testAuditArchiveKey + `"`
	const grouped = syscall + ` arch=c000003e syscall=257 success=yes pid=42 ppid=2 comm="touch" exe="/usr/bin/touch" ` + key + "\x1dARCH=x86_64" + path
	docs := make([]gin.H, 0, 4)
	for _, line := range []string{
		grouped,
		syscall + "\t" + key,
		syscall + " extra" + key,
		syscall + " key=(null)\x1d " + key,
	} {
		docs = append(docs, gin.H{"_source": gin.H{"message": line, "audit_archive_host_id": "221",
			"audit_archive_key": testAuditArchiveKey, "audit_archive_event": event}})
	}
	raw, err := handler.elasticsearchRequestRaw(ctx, cluster, http.MethodPost, "_ingest/pipeline/_simulate",
		gin.H{"pipeline": ruleAuditArchivePipeline(testAuditArchiveKey), "docs": docs})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Docs []struct {
			Doc *struct {
				Source struct {
					Time    time.Time `json:"@timestamp"`
					Message string    `json:"message"`
					Records []struct {
						Auditd struct {
							Log struct {
								Name string `json:"name"`
							} `json:"log"`
						} `json:"auditd"`
						Event struct {
							Action string `json:"action"`
						} `json:"event"`
						Process struct {
							PID int `json:"pid"`
						} `json:"process"`
						Error json.RawMessage `json:"error"`
					} `json:"audit_archive_records"`
				} `json:"_source"`
			} `json:"doc"`
			Error json.RawMessage `json:"error"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Docs) != len(docs) {
		t.Fatalf("unexpected simulation response: %s (%v)", raw, err)
	}
	for i, entry := range result.Docs {
		if len(entry.Error) != 0 || (entry.Doc != nil) != (i < 2) ||
			entry.Doc != nil && !entry.Doc.Source.Time.Equal(time.UnixMilli(1796203743403)) {
			t.Fatalf("unexpected ingest result at document %d: %s", i, raw)
		}
	}
	parsed := result.Docs[0].Doc.Source
	if parsed.Message != grouped || len(parsed.Records) != 2 || parsed.Records[0].Event.Action != "syscall" ||
		parsed.Records[0].Process.PID != 42 || len(parsed.Records[0].Error) != 0 ||
		parsed.Records[1].Event.Action != "path" || parsed.Records[1].Auditd.Log.Name != "/example" ||
		parsed.Records[1].Process.PID != 0 || len(parsed.Records[1].Error) != 0 {
		t.Fatalf("official parser lost, mixed, or changed event records: %s", raw)
	}
	unparsed := result.Docs[1].Doc.Source
	if unparsed.Message != syscall+"\t"+key || len(unparsed.Records) != 1 || len(unparsed.Records[0].Error) == 0 {
		t.Fatalf("an official per-record parse error must preserve the audit original: %s", raw)
	}
}

func TestE2ECommandAuditArchivePipeline(t *testing.T) {
	url := os.Getenv("AUDIT_ARCHIVE_ES_SMOKE_URL")
	if url == "" {
		t.Skip("set AUDIT_ARCHIVE_ES_SMOKE_URL for a disposable cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const event = "1796203743.403:12"
	stamp := time.UnixMilli(1796203743403)
	makeSource := func() gin.H {
		return gin.H{"audit_archive_host_id": "221", "audit_archive_key": testAuditArchiveKey, "audit_archive_event": event,
			"command_event": gin.H{"id": event, "time": stamp.Add(time.Hour), "auid": 0, "pid": 42, "syscall": "execve", "success": false}}
	}
	valid, historical, raw, extra, invalid := makeSource(), makeSource(), makeSource(), makeSource(), makeSource()
	valid["command_event"].(gin.H)["euid"] = 0
	invalid["command_event"].(gin.H)["euid"] = "0"
	valid["agent"] = gin.H{"version": "8.13.0"}
	raw["message"] = "raw event"
	extra["command_event"].(gin.H)["argv"] = []string{"private"}
	reply, err := (&Handler{}).elasticsearchRequestRaw(ctx, elasticsearchCluster{Hosts: url}, http.MethodPost, "_ingest/pipeline/_simulate",
		gin.H{"pipeline": commandAuditArchivePipeline(testAuditArchiveKey),
			"docs": []gin.H{{"_source": valid}, {"_source": historical}, {"_source": raw}, {"_source": extra}, {"_source": invalid}}})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Docs []struct {
			Doc *struct {
				Source json.RawMessage `json:"_source"`
			} `json:"doc"`
			Error json.RawMessage `json:"error"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(reply, &result); err != nil || len(result.Docs) != 5 ||
		result.Docs[0].Doc == nil || result.Docs[1].Doc == nil || len(result.Docs[2].Error) == 0 ||
		len(result.Docs[3].Error) == 0 || len(result.Docs[4].Error) == 0 {
		t.Fatalf("unexpected command pipeline simulation: %s (%v)", reply, err)
	}
	source := result.Docs[0].Doc.Source
	var hit auditArchiveRecord
	if err := json.Unmarshal(source, &hit); err != nil || !validArchivePayload(hit, stamp, true) ||
		hit.Command.EUID == nil || *hit.Command.EUID != 0 ||
		hit.Time != stamp.UTC().Format("2006-01-02T15:04:05.000Z07:00") || strings.Contains(string(source), `"agent"`) {
		t.Fatalf("incorrect command projection: %s (%v)", source, err)
	}
	var oldHit auditArchiveRecord
	if err := json.Unmarshal(result.Docs[1].Doc.Source, &oldHit); err != nil || !validArchivePayload(oldHit, stamp, true) || oldHit.Command.EUID != nil {
		t.Fatalf("historical projection must not acquire an execution identity: %s (%v)", result.Docs[1].Doc.Source, err)
	}
}

func TestE2ECombinedAuditArchiveStreams(t *testing.T) {
	url := os.Getenv("AUDIT_ARCHIVE_ES_SMOKE_URL")
	if url == "" {
		t.Skip("set AUDIT_ARCHIVE_ES_SMOKE_URL for a disposable cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	h := &Handler{}
	prefix := "smoke-" + strings.ToLower(rand.Text())
	cluster := elasticsearchCluster{Hosts: url, IndexPrefix: prefix}
	const event = "1796203743.403:12"
	const commandKey = "dj222222222222222222222222"
	euid := uint32(1011)
	stamp := time.UnixMilli(1796203743403).UTC()
	from, to := stamp.Add(-time.Second), stamp.Add(time.Second)
	streams := []struct {
		name, key string
		command   bool
	}{
		{prefix + "-host-audit-test--files-r1", testAuditArchiveKey, false},
		{prefix + "-host-audit-test--commands-r2", commandKey, true},
	}
	filebeat := os.Getenv("AUDIT_ARCHIVE_FILEBEAT_BIN")
	var inputs strings.Builder
	var filebeatDir string
	if filebeat != "" {
		filebeatDir = t.TempDir()
	}
	for i, route := range streams {
		pipeline := route.name + "-parse"
		if route.command {
			pipeline = route.name + "-command-parse"
		}
		t.Cleanup(func() {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			for _, path := range []string{"_data_stream/" + route.name, "_index_template/" + route.name + "-template",
				"_ingest/pipeline/" + pipeline, "_ilm/policy/" + route.name + "-retention"} {
				if _, err := h.elasticsearchRequestRaw(cleanup, cluster, http.MethodDelete, path, nil); err != nil {
					var upstream *elasticsearchHTTPError
					if !errors.As(err, &upstream) || upstream.code != http.StatusNotFound {
						t.Errorf("cleanup %s: %v", path, err)
					}
				}
			}
		})
		tier := retentionTierRow{RetentionValue: 7, RetentionUnit: "d", DailySizeGB: 1}
		if err := h.ensureRuleAuditArchive(ctx, cluster, route.name, int64(i+1), 1, route.key, tier, route.command); err != nil {
			t.Fatal(err)
		}
		doc := gin.H{"audit_archive_host_id": "221", "audit_archive_key": route.key, "audit_archive_event": event}
		if route.command {
			doc["command_event"] = auditevent.CommandEvent{ID: event, Time: stamp.Add(time.Hour), EUID: &euid, PID: 42, Syscall: "execve"}
		} else {
			doc["message"] = `type=SYSCALL msg=audit(` + event + `): arch=c000003e syscall=257 success=yes pid=42 ppid=2 comm="touch" exe="/usr/bin/touch" key="` + route.key + `"`
		}
		for _, id := range []string{"first", "copy"} {
			if filebeat != "" && id == "copy" {
				path := filepath.Join(filebeatDir, route.name+".ndjson")
				doc["_djadmin_archive_id"] = id
				raw, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				delete(doc, "_djadmin_archive_id")
				fmt.Fprintf(&inputs, "- type: filestream\n  id: %s\n  paths: [%q]\n  file_identity.path: ~\n  prospector.scanner.fingerprint.enabled: false\n  close.reader.on_eof: true\n  index: %s\n",
					route.name, path, route.name)
				if !route.command {
					fmt.Fprintf(&inputs, "  pipeline: %s\n", pipeline)
				}
				inputs.WriteString("  parsers:\n    - ndjson:\n        target: ''\n        overwrite_keys: true\n        document_id: _djadmin_archive_id\n")
				continue
			}
			if _, err := h.elasticsearchRequestRaw(ctx, cluster, http.MethodPut, route.name+"/_create/"+id+"?refresh=true", doc); err != nil {
				t.Fatal(err)
			}
		}
		if route.command {
			doc["message"] = "synthetic raw event"
			_, err := h.elasticsearchRequestRaw(ctx, cluster, http.MethodPut, route.name+"/_create/not-projected?pipeline=_none", doc)
			var upstream *elasticsearchHTTPError
			if !errors.As(err, &upstream) || upstream.code != http.StatusBadRequest || !strings.Contains(err.Error(), "invalid command audit envelope") {
				t.Fatalf("final pipeline did not reject raw input: %v", err)
			}
		}
	}
	if filebeat != "" {
		config := fmt.Sprintf("filebeat.inputs:\n%ssetup.ilm.enabled: false\nsetup.template.enabled: false\noutput.elasticsearch.hosts: [%q]\nlogging.level: warning\n", inputs.String(), url)
		path := filepath.Join(filebeatDir, "filebeat.yml")
		if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, filebeat, "-e", "-c", path, "--path.home", filebeatDir)
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			cancel()
			_ = cmd.Wait()
			if t.Failed() {
				t.Logf("isolated Filebeat: %s", output.String())
			}
		}()
	}
	for _, route := range streams {
		for {
			records, err := h.ruleAuditArchiveEventRecords(ctx, cluster, route.name, 221, route.key, from, to, []string{event}, route.command)
			if err != nil {
				t.Fatal(err)
			}
			if len(records) == 2 {
				for _, record := range records {
					if route.command && (record.Command == nil || !record.Command.Time.Equal(stamp) ||
						record.Command.EUID == nil || *record.Command.EUID != euid) {
						t.Fatalf("command projection did not preserve event time and execution identity: %+v", record)
					}
				}
				break
			}
			if filebeat == "" || len(records) > 2 {
				t.Fatalf("unexpected archive copies: %+v", records)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("Filebeat did not deliver the second copy to %s: %v", route.name, ctx.Err())
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	keys := func(after *archiveEventSortKey) []archiveEventSortKey {
		t.Helper()
		pages := make([][]archiveEventSortKey, 0, len(streams))
		for _, route := range streams {
			page, err := h.archivePageKeys(ctx, cluster, route.name, 221, route.key, from, to, after, true)
			if err != nil {
				t.Fatal(err)
			}
			pages = append(pages, page)
		}
		result, _, _ := mergeArchivePage(pages)
		return result
	}
	first := keys(nil)
	if len(first) != 2 || first[0].Rule != commandKey || first[1].Rule != testAuditArchiveKey ||
		first[0].Event != event || first[1].Event != event {
		t.Fatalf("unexpected merged keys: %+v", first)
	}
	if next := keys(&first[0]); len(next) != 1 || next[0] != first[1] {
		t.Fatalf("composite cursor lost same-event rule tie: %+v", next)
	}
}

func TestE2ERuleAuditArchivePage(t *testing.T) {
	host := os.Getenv("AUDIT_ARCHIVE_SMOKE_HOST")
	if host == "" {
		t.Skip("set AUDIT_ARCHIVE_SMOKE_HOST, AUDIT_ARCHIVE_SMOKE_KEY and AUDIT_ARCHIVE_SMOKE_FROM for read-only archive verification")
	}
	id, err := strconv.ParseInt(host, 10, 64)
	from, parseErr := time.Parse(time.RFC3339, os.Getenv("AUDIT_ARCHIVE_SMOKE_FROM"))
	key := os.Getenv("AUDIT_ARCHIVE_SMOKE_KEY")
	if err != nil || id < 1 || parseErr != nil || !auditArchiveKey.MatchString(key) {
		t.Fatal("invalid archive smoke query scope")
	}
	handler := auditArchiveSmokeHandler(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	to := from.Add(time.Hour)
	page, err := handler.auditArchiveResult(ctx, id, key, from, to, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if commands, ok := page["events"].([]auditevent.CommandEvent); ok {
		if len(commands) == 0 || len(commands) > auditArchivePageSize || page["output"] != nil {
			t.Fatalf("unexpected command archive page: %d events", len(commands))
		}
		_, err := handler.auditArchiveResult(ctx, id, key, from, to, "", commands[0].ID)
		if app, ok := apperror.As(err); !ok || app.Code() != 409 {
			t.Fatalf("command archive must reject raw detail: %v", err)
		}
		return
	}
	events := page["events"].([]auditevent.Summary)
	if len(events) == 0 || len(events) > auditArchivePageSize || page["output"] != nil {
		t.Fatalf("unexpected archive summary page: %d events", len(events))
	}
	detail, err := handler.auditArchiveResult(ctx, id, key, from, to, "", events[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if raw, ok := detail["output"].(string); !ok || !strings.Contains(raw, "msg=audit("+events[0].ID+")") {
		t.Fatal("the selected summary did not resolve to its audit original")
	}
}

func envValue(key string) string {
	file, _ := os.Open("../../config.env")
	if file == nil {
		file, _ = os.Open("config.env")
	}
	if file == nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, key+"=") {
			return strings.Trim(strings.TrimPrefix(line, key+"="), `"'`)
		}
	}
	return ""
}

// 现场样例（用户 2026-09-19 提供）：Spring Boot 默认控制台格式 + Oracle 连接异常堆栈。
const realSample = `2026-09-19 19:29:50.158 ERROR 3229551 --- [eate-1106216507] com.alibaba.druid.pool.DruidDataSource   : create connection SQLException, url: jdbc:oracle:thin:@//192.168.201.207:1521/acdm, errorCode 12514, state 08006

java.sql.SQLRecoverableException: Listener refused the connection with the following error:
ORA-12514, TNS:listener does not currently know of service requested in connect descriptor
 
        at oracle.jdbc.driver.T4CConnection.logon(T4CConnection.java:774)
        at oracle.jdbc.driver.PhysicalConnection.connect(PhysicalConnection.java:688)
        at com.alibaba.druid.pool.DruidAbstractDataSource.createPhysicalConnection(DruidAbstractDataSource.java:1703)
        at com.alibaba.druid.pool.DruidDataSource$CreateConnectionThread.run(DruidDataSource.java:2946)
Caused by: oracle.net.ns.NetException: Listener refused the connection with the following error:
ORA-12514, TNS:listener does not currently know of service requested in connect descriptor
 
        at oracle.net.ns.NSProtocolNIO.negotiateConnection(NSProtocolNIO.java:271)
        at oracle.net.ns.NSProtocol.connect(NSProtocol.java:317)
        ... 6 common frames omitted
2026-09-19 19:29:51.001 INFO 3229551 --- [main] com.example.Foo : 下一条正常记录`

func TestE2ERealSample(t *testing.T) {
	dsn := envValue("MYSQL_DSN")
	if dsn == "" {
		t.Skip("读不到 MYSQL_DSN")
	}
	db, _ := sql.Open("mysql", dsn)
	defer db.Close()
	var startPattern, body string
	var multiline bool
	if err := db.QueryRow(`SELECT start_pattern, multiline_enabled, pipeline_body
		FROM monitor_log_processing_rule WHERE name = 'springboot-tomcat-exception'`).
		Scan(&startPattern, &multiline, &body); err != nil {
		t.Fatalf("%v", err)
	}
	var pipeline map[string]any
	_ = json.Unmarshal([]byte(body), &pipeline)

	// 模拟反向读取窗口：开头再切一段"上一条记录的残尾"
	tail := "\tat com.example.Cut(From.java:1)\n" + realSample

	docs, err := logSampleDocs(tail, multiline, startPattern)
	if err != nil {
		t.Fatalf("还原记录失败：%v", err)
	}
	fmt.Printf("还原出 %d 条记录：\n", len(docs))
	for index, doc := range docs {
		message := doc.(map[string]any)["message"].(string)
		fmt.Printf("  --- 记录 %d（%d 行，%d 字节）---\n%s\n", index+1, len(strings.Split(message, "\n")), len(message), message)
	}

	var hosts, user, encrypted string
	_ = db.QueryRow("SELECT hosts, username, password FROM monitor_elasticsearch_cluster WHERE enabled = TRUE ORDER BY is_default DESC, id LIMIT 1").
		Scan(&hosts, &user, &encrypted)
	encryptor, _ := assets.NewSecretEncryptor("", envValue("JWT_SECRET"))
	password, _ := encryptor.Decrypt(encrypted)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	wrapped := []any{}
	for _, doc := range docs {
		wrapped = append(wrapped, map[string]any{"_source": doc})
	}
	payload, _ := json.Marshal(map[string]any{"pipeline": pipeline, "docs": wrapped})
	request, _ := http.NewRequest("POST", hosts+"/_ingest/pipeline/_simulate", bytes.NewReader(payload))
	request.SetBasicAuth(user, password)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%v", err)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("HTTP %d %s", response.StatusCode, string(raw))
	}
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	for index, rawDoc := range result["docs"].([]any) {
		source := rawDoc.(map[string]any)["doc"].(map[string]any)["_source"].(map[string]any)
		appFields, _ := source["app_fields"].(map[string]any)
		fmt.Printf("\n记录 %d → log_level=%v @timestamp=%v\n  log_message=%.60v\n  error_fingerprint=%v\n  app_fields=%v\n",
			index+1, source["log_level"], source["@timestamp"], source["log_message"], source["error_fingerprint"], appFields)
	}
	if missing := missingRequiredDocumentFields(result); len(missing) > 0 {
		t.Fatalf("认证判定不通过，缺：%v", missing)
	}
	fmt.Println("\n认证判定：通过（必备字段齐）")
}

// TestE2ELegacyRenameIsRejectedOnRealCluster 现场回归（kul 的 tomcat，2026-09-19）：
// 把规则改回**当时的样子**（首位多一个 `rename log → message`，Fluent Bit 时代的遗留），
// 用真实样例在真集群上跑 —— 必须被判"不通过"。
//
// 这条用例存在的意义：那套写法在"样例只有 message"的旧口径下**永远判通过**，而主机上每一条事件
// 都被 ES 以 400 拒收。它把"校验必须能看见真实载荷造成的破坏"钉在真集群语义上（不是 mock 假设）。
func TestE2ELegacyRenameIsRejectedOnRealCluster(t *testing.T) {
	dsn := envValue("MYSQL_DSN")
	if dsn == "" {
		t.Skip("读不到 MYSQL_DSN")
	}
	database, _ := sql.Open("mysql", dsn)
	defer database.Close()
	var startPattern, body string
	var multiline bool
	if err := database.QueryRow(`SELECT start_pattern, multiline_enabled, pipeline_body
		FROM monitor_log_processing_rule WHERE name = 'springboot-tomcat-exception'`).
		Scan(&startPattern, &multiline, &body); err != nil {
		t.Fatalf("%v", err)
	}
	var pipeline map[string]any
	if err := json.Unmarshal([]byte(body), &pipeline); err != nil {
		t.Fatalf("解析 pipeline 失败：%v", err)
	}
	// 把它改回现场形态。
	legacy := map[string]any{"rename": map[string]any{
		"field": "log", "ignore_missing": true, "override": true, "target_field": "message",
	}}
	pipeline["processors"] = append([]any{legacy}, pipeline["processors"].([]any)...)

	var hosts, user, encrypted string
	var prefix string
	_ = database.QueryRow("SELECT hosts, username, password, index_prefix FROM monitor_elasticsearch_cluster WHERE enabled = TRUE ORDER BY is_default DESC, id LIMIT 1").
		Scan(&hosts, &user, &encrypted, &prefix)
	encryptor, _ := assets.NewSecretEncryptor("", envValue("JWT_SECRET"))
	password, _ := encryptor.Decrypt(encrypted)

	docs, err := logSampleDocs(realSample, multiline, startPattern)
	if err != nil {
		t.Fatalf("还原记录失败：%v", err)
	}
	handler := &Handler{}
	context := ginContextForTest()
	cluster := elasticsearchCluster{Hosts: hosts, Username: user, Password: password, IndexPrefix: prefix, Timeout: 10}
	result, err := handler.simulatePipeline(context, cluster, "", pipeline, docs)
	if err != nil {
		t.Fatalf("simulate: %v", err)
	}
	missing, _ := result["missing_fields"].([]string)
	if len(missing) == 0 {
		t.Fatal("现场形态的规则（rename log→message）必须被判不通过——否则平台又会给出「全绿」的假信号")
	}
	hint := clobberedMessageHint(result, realSample)
	if !strings.Contains(hint, "rename log") {
		t.Fatalf("应指出 message 被搬成了对象，得到 %q", hint)
	}
	fmt.Printf("现场形态判定：不通过（缺 %v）；%s\n", missing, hint)
}
