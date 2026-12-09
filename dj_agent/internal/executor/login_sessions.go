package executor

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/chlinwei/djadmin/dj_agent/internal/protocol"
)

type loginSession struct {
	User    string `json:"user"`
	TTY     string `json:"tty"`
	Source  string `json:"source"`
	LoginAt string `json:"login_at,omitempty"`
	Idle    string `json:"idle"`
	What    string `json:"what,omitempty"`
}

type loginOutput struct{ buffer bytes.Buffer }

func (b *loginOutput) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > 128*1024 {
		return 0, errors.New("login observation output exceeds limit")
	}
	return b.buffer.Write(p)
}

func runLoginObservation(ctx context.Context, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "TZ=UTC", "COLUMNS=512", "PROCPS_USERLEN=32", "PROCPS_FROMLEN=48"}
	var output loginOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return output.buffer.String(), nil
}

var wColumns = regexp.MustCompile(`^(\S+)\s+(\S+)\s+(?:(\S+)\s+)?(\d{2}:\d{2}|\w{3}\d{1,2}|\d{1,2}\w{3}\d{2}|\?+)\s+(\S+)\s+\S+\s+\S+(?:\s+(.*))?$`)

func parseLoginSessions(wOutput, whoOutput string, includeWhat bool) ([]loginSession, error) {
	lines := strings.Split(strings.TrimRight(wOutput, "\r\n"), "\n")
	if len(lines) < 2 {
		return nil, errors.New("missing w session headings")
	}
	head := strings.Join(strings.Fields(lines[1]), " ")
	if head != "USER TTY FROM LOGIN@ IDLE JCPU PCPU WHAT" && head != "USER TTY LOGIN@ IDLE JCPU PCPU WHAT" {
		return nil, errors.New("unrecognized w session headings")
	}
	// w's LOGIN@ is abbreviated. who supplies the full UTC timestamp for the same user and TTY.
	logins := make(map[[2]string]string)
	for _, line := range strings.Split(whoOutput, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 {
			if stamp, err := time.Parse("2006-01-02 15:04", fields[2]+" "+fields[3]); err == nil {
				logins[[2]string{fields[0], fields[1]}] = stamp.Format(time.RFC3339)
			}
		}
	}
	sessions := make([]loginSession, 0, len(lines)-2)
	for _, line := range lines[2:] {
		match := wColumns.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil || len(sessions) >= 128 || len(match[6]) > 2048 {
			return nil, errors.New("invalid or oversized w session output")
		}
		session := loginSession{User: match[1], TTY: match[2], Source: match[3], Idle: match[5],
			LoginAt: logins[[2]string{match[1], match[2]}]}
		if includeWhat {
			session.What = match[6]
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func observeLoginSessions(ctx context.Context, job protocol.Job) protocol.JobResult {
	start := time.Now()
	includeWhat, ok := job.Params["include_what"].(bool)
	if runtime.GOOS != "linux" || !ok || len(job.Params) != 1 || job.Type != protocol.TaskTypeCustom ||
		job.Command != "" || len(job.Args) != 0 || job.WorkDir != "" || len(job.Env) != 0 {
		return failedJobResult(job, start, errors.New("invalid Linux login session observation"))
	}
	wOutput, err := runLoginObservation(ctx, "/usr/bin/w", "-i")
	if err != nil {
		return failedJobResult(job, start, err)
	}
	whoOutput, err := runLoginObservation(ctx, "/usr/bin/who")
	if err != nil {
		return failedJobResult(job, start, err)
	}
	sessions, err := parseLoginSessions(wOutput, whoOutput, includeWhat)
	if err != nil {
		return failedJobResult(job, start, err)
	}
	return protocol.JobResult{JobID: job.JobID, Type: job.Type, Action: job.Action, Status: protocol.StatusSuccess,
		StartedAt: start, FinishedAt: time.Now(), Data: map[string]any{"sessions": sessions}}
}
