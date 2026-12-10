package inspection

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	db "autoadmin/internal/platform/database/generated"

	"github.com/gin-gonic/gin"
)

type credentialDispatch struct {
	handler    *Handler
	ctx        context.Context
	taskID     int64
	target     runTarget
	generation uint64
	tx         *sql.Tx
	reviews    map[int64]bindingCredentialReview
	values     map[int64]string
	injected   bool
}

func (dispatch *credentialDispatch) close() {
	if dispatch.tx != nil {
		_ = dispatch.tx.Rollback()
	}
}

func (dispatch *credentialDispatch) inject(check runCheck, compiled gin.H) error {
	if dispatch.handler.credentialDecryptor == nil {
		return errors.New("应用密码解密器未初始化，未下发")
	}
	if dispatch.generation == 0 {
		return errors.New("目标 Agent 未建立可用会话，未下发应用密码")
	}
	if dispatch.tx == nil {
		tx, err := dispatch.handler.db.BeginTx(dispatch.ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return dispatch.loadError(err)
		}
		dispatch.tx = tx
		dispatch.reviews = map[int64]bindingCredentialReview{}
		dispatch.values = map[int64]string{}
	}
	queries := db.New(dispatch.tx)
	review, found := dispatch.reviews[check.BindingID]
	if !found {
		var err error
		review, err = reviewBindingCredentials(dispatch.ctx, queries, dispatch.taskID, check.BindingID, nil)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("巡检绑定已删除，未下发应用密码")
		}
		if err != nil {
			return dispatch.loadError(err)
		}
		dispatch.reviews[check.BindingID] = review
	}
	if !review.enabled {
		return errors.New("巡检任务或组已停用，未下发应用密码")
	}
	if review.Grant == nil {
		return errors.New("当前绑定未授权应用密码")
	}
	if review.Grant.ServiceID == 0 && !review.acceptsReferences(review.Grant.References) {
		return errors.New("绑定的应用密码引用不可用，请检查凭据配置")
	}
	rendered, err := reviewedCredentialCheck(dispatch.target, compiled)
	if err != nil {
		return err
	}
	digest, err := credentialDigest(rendered)
	if err != nil {
		return dispatch.loadError(err)
	}
	if err := review.validatePlan(digest); err != nil {
		return fmt.Errorf("绑定 #%d：%w；未下发应用密码", check.BindingID, err)
	}
	if err := injectCommandCredentials(compiled, review.Grant.References, func(id int64) (string, error) {
		if value, ok := dispatch.values[id]; ok {
			return value, nil
		}
		row, err := queries.GetCredential(dispatch.ctx, id)
		if err != nil {
			return "", dispatch.loadError(err)
		}
		value, err := dispatch.handler.credentialDecryptor.DecryptApplicationPassword(row.AuthType, row.Password.String)
		if err != nil || value == "" || strings.ContainsRune(value, 0) {
			return "", errors.New("应用密码不可用，未下发")
		}
		dispatch.values[id] = value
		return value, nil
	}); err != nil {
		return err
	}
	dispatch.injected = true
	return nil
}

func (dispatch *credentialDispatch) loadError(err error) error {
	slog.Error("load inspection credential approval", "task_id", dispatch.taskID, "host_id", dispatch.target.HostID, "error", err)
	return errors.New("读取应用密码授权失败，未下发")
}

func injectCommandCredentials(compiled gin.H, references map[string]int64, lookup func(int64) (string, error)) error {
	config, _ := compiled["config"].(gin.H)
	commands, _ := config["input_commands"].([]any)
	injected := false
	for _, raw := range commands {
		command, _ := raw.(gin.H)
		rawNames, exists := command["credential_env"]
		if !exists {
			continue
		}
		names, ok := rawNames.([]any)
		if !ok || len(names) == 0 {
			return errors.New("凭据变量配置无效，未下发")
		}
		ordinaryEnv, _ := command["env"].(map[string]any)
		env := make(map[string]any, len(ordinaryEnv)+len(names))
		maps.Copy(env, ordinaryEnv)
		for _, rawName := range names {
			name, ok := rawName.(string)
			id := references[name]
			if !ok || id <= 0 {
				return errors.New("凭据变量缺少授权，未下发")
			}
			if _, duplicate := env[name]; duplicate {
				return errors.New("凭据变量与其他变量冲突，未下发")
			}
			value, err := lookup(id)
			if err != nil {
				return err
			}
			env[name] = value
		}
		command["env"] = env
		delete(command, "credential_env")
		injected = true
	}
	if !injected {
		return errors.New("未找到要注入凭据的采集命令")
	}
	return nil
}

func (dispatch *credentialDispatch) redact(results []checkResult, message string) string {
	if !dispatch.injected {
		return message
	}
	values := slices.Collect(maps.Values(dispatch.values))
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, value := range values {
		pairs = append(pairs, value, "[REDACTED]")
	}
	replace := strings.NewReplacer(pairs...).Replace
	for i := range results {
		row := &results[i]
		row.Name, row.Message = replace(row.Name), replace(row.Message)
		row.Key, row.Type = replace(row.Key), replace(row.Type)
		switch row.Status {
		case "pass", "fail", "skipped", "error":
		default:
			row.Status = "error"
		}
		row.Expected, row.Actual = redactCredentialValue(row.Expected, replace), redactCredentialValue(row.Actual, replace)
	}
	return replace(message)
}

func redactCredentialValue(value any, replace func(string) string) any {
	switch typed := value.(type) {
	case string:
		return replace(typed)
	case float64:
		original := fmt.Sprint(typed)
		if redacted := replace(original); redacted != original {
			return redacted
		}
	case []any:
		for i, item := range typed {
			typed[i] = redactCredentialValue(item, replace)
		}
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[replace(key)] = redactCredentialValue(item, replace)
		}
		return out
	}
	return value
}
