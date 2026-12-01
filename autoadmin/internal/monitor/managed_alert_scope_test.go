package monitor

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoadmin/internal/api/response"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"
)

func TestManagedApplicationRuleScopesBeforeAggregation(t *testing.T) {
	rule := managedRule{
		Expression: `sum(rate(mysql_read_total{service_id!="99"}[5m])) / sum(mysql_threads) > 10`,
		ServiceIDs: []int64{12, 42},
	}
	scoped, err := managedRuleExpression(rule)
	if err != nil {
		t.Fatal(err)
	}
	counts := assertScopedAlertSelectors(t, scoped)
	if counts["12"] != 2 || counts["42"] != 2 || len(counts) != 2 ||
		!strings.Contains(scoped, `mysql_read_total{service_id!="99",service_id="12"}`) {
		t.Fatalf("unexpected scoped expression: %s (%v)", scoped, counts)
	}
	rule.Expression = `vector(1)`
	if _, err := managedRuleExpression(rule); err == nil {
		t.Fatal("selector-free expression must not become an application alert")
	}
}

func assertScopedAlertSelectors(t *testing.T, expression string) map[string]int {
	t.Helper()
	expr, err := parser.ParseExpr(expression)
	if err != nil {
		t.Error(err)
		return nil
	}
	counts := map[string]int{}
	parser.Inspect(expr, func(node parser.Node, parents []parser.Node) error {
		selector, ok := node.(*parser.VectorSelector)
		if !ok {
			return nil
		}
		var service string
		for _, parent := range parents {
			if call, ok := parent.(*parser.Call); ok && call.Func.Name == "label_replace" {
				if dest, ok := call.Args[1].(*parser.StringLiteral); ok && dest.Val == alertServiceLabel {
					service = call.Args[2].(*parser.StringLiteral).Val
					break
				}
			}
		}
		for _, matcher := range selector.LabelMatchers {
			if service != "" && matcher.String() == fmt.Sprintf(`service_id=%q`, service) {
				counts[service]++
				return nil
			}
		}
		t.Errorf("selector %s is not restricted to its result service %q", selector, service)
		return nil
	})
	return counts
}

func TestPublishManagedApplicationRules(t *testing.T) {
	for _, allTargetsPresent := range []bool{false, true} {
		t.Run(fmt.Sprint(allTargetsPresent), func(t *testing.T) {
			handler, mock, _ := notificationTestHandler(t)
			handler.client = &http.Client{Timeout: 5 * time.Second}
			var executed string
			evaluator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/rules" {
					t.Errorf("unexpected evaluator request: %s %s", r.Method, r.URL)
				}
				fmt.Fprint(w, `{"status":"success","data":{"groups":[]}}`)
			}))
			defer evaluator.Close()
			t.Setenv("VMALERT_READ_URL", evaluator.URL)
			prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/targets":
					if r.Method != http.MethodGet || r.URL.Query().Get("state") != "active" {
						t.Errorf("unexpected target request: %s %s", r.Method, r.URL)
					}
					targets := []map[string]any{{"labels": map[string]string{"service_id": "12", "job": "mysql"}},
						{"labels": map[string]string{"host_id": "42", "job": "node_exporter"}}}
					if allTargetsPresent {
						targets = append(targets, map[string]any{"labels": map[string]string{"service_id": "42", "job": "mysql"}})
					}
					json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"activeTargets": targets}})
				case "/api/v1/query":
					counts := assertScopedAlertSelectors(t, r.URL.Query().Get("query"))
					if !allTargetsPresent || r.Method != http.MethodGet || counts["12"] != 1 || counts["42"] != 1 || len(counts) != 2 {
						t.Errorf("unexpected query request %s %s", r.Method, r.URL)
					}
					fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
				default:
					t.Errorf("unexpected Prometheus request %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer prometheus.Close()
			stored := []byte(`{"groups":[{"id":"g","name":"mysql","interval_seconds":30,"scope":"application","application_id":3},{"id":"unbound","name":"unused","interval_seconds":30,"scope":"application","application_id":3}],"rules":[{"id":"r","name":"MysqlThreads","group":"mysql","expression":"sum(mysql_threads) > 10","severity":"warning","enabled":true},{"id":"unused","name":"UnusedGroup","group":"unused","expression":"sum(mysql_threads) > 10","severity":"warning","enabled":true}]}`)
			mock.ExpectQuery("GetManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(stored))
			expectAlertServiceBindings(mock)
			mock.ExpectQuery("GetConfigValueByKey").WithArgs("monitor.prometheus.base_url").
				WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(prometheus.URL))
			want := 400
			if allTargetsPresent {
				want = 200
				mock.ExpectBegin()
				mock.ExpectQuery("LockManagedAlertDraft").WillReturnRows(sqlmock.NewRows([]string{"rules"}).AddRow(stored))
				expectAlertServiceBindings(mock)
				mock.ExpectExec("CreateManagedAlertRelease").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), captureAlertYAML{&executed}).
					WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			}
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest(http.MethodPost, "/monitor/alert-rules/publish/", nil)
			handler.PublishManagedAlertRules(c)
			var body response.Envelope
			if json.Unmarshal(out.Body.Bytes(), &body) != nil || body.Code != want {
				t.Fatalf("unexpected response: %s", out.Body)
			}
			if allTargetsPresent {
				var release struct {
					Groups []struct{ Rules []struct{ Expr string } }
				}
				if err := yaml.Unmarshal([]byte(executed), &release); err != nil || len(release.Groups) != 1 || len(release.Groups[0].Rules) != 1 {
					t.Fatalf("missing published YAML: %s (%v)", executed, err)
				}
				counts := assertScopedAlertSelectors(t, release.Groups[0].Rules[0].Expr)
				if counts["12"] != 1 || counts["42"] != 1 || len(counts) != 2 {
					t.Fatalf("unexpected published scopes: %v", counts)
				}
			} else if !strings.Contains(body.Msg, "#42") {
				t.Fatalf("missing unmatched service information: %s", out.Body)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type captureAlertYAML struct{ value *string }

func (destination captureAlertYAML) Match(value driver.Value) bool {
	raw, ok := value.(string)
	if ok {
		*destination.value = raw
	}
	return ok
}

func expectAlertServiceBindings(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("ListAlertServiceGroupBindings").WillReturnRows(sqlmock.NewRows([]string{"service_id", "group_id", "application_id"}).
		AddRow(12, "g", 3).AddRow(42, "g", 3))
}
