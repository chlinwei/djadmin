//go:build linux

package executor

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// audit-userspace's ausearch end_of_event_timeout defaults to two seconds.
	// Advance this boundary on kernel event time, or after a quiet current log
	// at EOF; never use read chunk boundaries as event boundaries.
	archiveEventTimeout = 2 * time.Second
	archiveMaxGroups    = 4096
	archiveMaxRecords   = 256
	archiveMaxEvent     = 256 << 10
	archiveMaxPending   = 4 << 20
)

var auditArchiveRecordHead = regexp.MustCompile(`^(?:node=([^\s\x00]+) )?type=([A-Z0-9_]+|UNKNOWN\[[0-9]+\]) msg=audit\(([0-9]{1,14})\.([0-9]{3}):([0-9]{1,20})\):`)
var auditArchiveRecordKey = regexp.MustCompile(`(?:^|[ \t])key="(dj[0-9a-f]{24})"[ \t]*$`)

type archiveGroup struct {
	ID        string
	Stamp     int64
	Records   []string
	Size      int
	Syscall   bool
	Key       string
	Target    string
	Host      string
	EOE       bool
	Exec      bool
	Projected bool               `json:",omitempty"`
	Command   *commandAuditEvent `json:",omitempty"`
}

type archiveDocument struct {
	Message string             `json:"message,omitempty"`
	Command *commandAuditEvent `json:"command_event,omitempty"`
	Event   string             `json:"audit_archive_event"`
	Key     string             `json:"audit_archive_key"`
	Host    string             `json:"audit_archive_host_id"`
	DocID   string             `json:"_djadmin_archive_id"`
}

type archiveAssembler struct {
	Groups   map[string]*archiveGroup
	Ended    map[string]int64
	High     int64
	Closed   int64
	Pending  int
	LastRead int64
	Late     int
	Partial  int `json:",omitempty"`
}

func (a *archiveAssembler) accept(line string, state *archiveState) error {
	if line == "" {
		return nil
	}
	if !utf8.ValidString(line) {
		return errors.New("audit archive encountered a non-UTF-8 kernel record")
	}
	head := auditArchiveRecordHead.FindStringSubmatch(line)
	if head == nil {
		return errors.New("audit archive encountered an unrecognized kernel record")
	}
	sec, _ := strconv.ParseInt(head[3], 10, 64)
	ms, _ := strconv.ParseInt(head[4], 10, 64)
	stamp := sec*1000 + ms
	id := head[3] + "." + head[4] + ":" + head[5]
	identity := head[1] + "\x00" + id
	if stamp <= a.Closed || a.Ended[identity] != 0 {
		a.Late++
		return nil
	}
	a.High = max(a.High, stamp)
	// EXECVE can arrive before SYSCALL. Use only its identity to fence the
	// raw route; never copy arguments or arbitrary records into pending data.
	if head[2] != "EXECVE" && !rawArchiveRecordType(head[2]) {
		return nil
	}
	if a.Groups == nil {
		a.Groups = make(map[string]*archiveGroup)
	}
	group := a.Groups[identity]
	if group == nil {
		if len(a.Groups) >= archiveMaxGroups {
			return errors.New("audit archive exceeded the active-event limit")
		}
		group = &archiveGroup{ID: id, Stamp: stamp}
		a.Groups[identity] = group
	}
	if group.EOE {
		return errors.New("audit archive found a kernel record after EOE")
	}
	if head[2] == "SYSCALL" {
		if group.Syscall {
			return errors.New("audit archive found multiple SYSCALL records for one kernel event")
		}
		group.Syscall = true
	}
	nativeExec := head[2] == "SYSCALL" && isSupportedExecAuditRecord(line[len(head[0]):])
	if !group.Projected && (head[2] == "EXECVE" || nativeExec) {
		a.markExecution(group)
	}
	if head[2] == "SYSCALL" {
		raw, _, _ := strings.Cut(line[len(head[0]):], "\x1d")
		match := auditArchiveRecordKey.FindStringSubmatch(raw)
		if match != nil {
			key := match[1]
			if route, ok := state.Routes[key]; ok {
				if route.Command {
					a.markExecution(group)
					if stamp <= route.After {
						return nil
					}
					events, err := projectCommandAudit(line, key, route.CommandScope)
					if err != nil {
						return err
					}
					if len(events) == 1 {
						group.Command = &events[0]
						group.Key, group.Host, group.Target = key, state.Host, archiveDestination(state.Host, state.Output, route.Stream)
					}
				} else if (route.Syscall || route.ExecWatch && nativeExec) && stamp > route.After {
					// Before the keyed SYSCALL no preceding records are confirmed to belong to this projection.
					a.Pending -= group.Size
					group.Size, group.Records = 0, nil
					group.Projected = true
					group.Key, group.Host, group.Target = key, state.Host, archiveDestination(state.Host, state.Output, route.Stream)
				} else if !route.ExecWatch && !route.Syscall && !group.Exec && stamp > route.After {
					group.Key, group.Host, group.Target = key, state.Host, archiveDestination(state.Host, state.Output, route.Stream)
				}
			}
		}
	}
	if group.Exec {
		group.EOE = head[2] == "EOE"
		if !group.Projected {
			return nil
		}
	}
	if group.Projected {
		group.EOE = head[2] == "EOE"
		line = executionWatchLine(line, head[0], head[2])
		if line == "" {
			return nil
		}
	}
	size := len(line) + 1
	if group.Size+size > archiveMaxEvent || a.Pending+size > archiveMaxPending || len(group.Records) >= archiveMaxRecords {
		return errors.New("audit archive exceeded the pending record limit")
	}
	group.Size += size
	a.Pending += size
	group.Records = append(group.Records, line)
	group.EOE = head[2] == "EOE"
	return nil
}

func (a *archiveAssembler) markExecution(group *archiveGroup) {
	a.Pending -= group.Size
	group.Size, group.Records, group.Exec = 0, nil, true
	if group.Command == nil {
		group.Key, group.Host, group.Target = "", "", ""
	}
}

func (a *archiveAssembler) discardUnclassified() {
	for _, group := range a.Groups {
		if !group.Syscall && group.Size != 0 {
			a.Pending -= group.Size
			group.Size, group.Records = 0, nil
			a.Partial++
		}
	}
}

func (a *archiveAssembler) redactPendingArguments() {
	for _, group := range a.Groups {
		if group.Projected {
			for i, line := range group.Records {
				head := auditArchiveRecordHead.FindStringSubmatch(line)
				safe := ""
				if head != nil {
					safe = executionWatchLine(line, head[0], head[2])
				}
				a.Pending += len(safe) - len(line)
				group.Size += len(safe) - len(line)
				group.Records[i] = safe
			}
			group.Records = slices.DeleteFunc(group.Records, func(line string) bool {
				if line == "" {
					a.Pending--
					group.Size--
					return true
				}
				return false
			})
			continue
		}
		for _, line := range group.Records {
			head := auditArchiveRecordHead.FindStringSubmatch(line)
			if head != nil && (head[2] == "EXECVE" || head[2] == "SYSCALL" && isSupportedExecAuditRecord(line[len(head[0]):])) {
				a.markExecution(group)
				break
			}
		}
		if group.Exec {
			continue
		}
		group.Records = slices.DeleteFunc(group.Records, func(line string) bool {
			head := auditArchiveRecordHead.FindStringSubmatch(line)
			if head == nil || rawArchiveRecordType(head[2]) {
				return false
			}
			n := len(line) + 1
			group.Size -= n
			a.Pending -= n
			return true
		})
	}
}

func rawArchiveRecordType(kind string) bool {
	switch kind {
	case "SYSCALL", "PATH", "CWD", "EOE":
		return true
	default:
		return false
	}
}

func (a *archiveAssembler) finish(now time.Time, eof bool) ([]archiveDelivery, error) {
	cutoff := max(a.Closed, a.High-archiveEventTimeout.Milliseconds())
	if eof && a.LastRead != 0 && now.UnixMilli()-a.LastRead >= archiveEventTimeout.Milliseconds() {
		cutoff = a.High
	}
	for identity, stamp := range a.Ended {
		if stamp <= cutoff {
			delete(a.Ended, identity)
		}
	}
	ready := make([]string, 0)
	for identity, group := range a.Groups {
		if group.Stamp <= cutoff || group.EOE {
			ready = append(ready, identity)
		}
	}
	slices.Sort(ready)
	var deliveries []archiveDelivery
	for _, identity := range ready {
		group := a.Groups[identity]
		delete(a.Groups, identity)
		a.Pending -= group.Size
		if group.Stamp > cutoff {
			if len(a.Ended) >= archiveMaxGroups {
				return nil, errors.New("audit archive exceeded the completed-event limit")
			}
			if a.Ended == nil {
				a.Ended = make(map[string]int64)
			}
			a.Ended[identity] = group.Stamp
		}
		if group.Target != "" {
			doc := archiveDocument{
				Message: strings.Join(group.Records, "\n"),
				Command: group.Command,
				Event:   group.ID, Key: group.Key, Host: group.Host,
				DocID: archiveHash(fmt.Sprintf("%s\x00%s\x00%s", group.Target, identity, group.Key)),
			}
			deliveries = append(deliveries, archiveDelivery{group.Target, doc})
		}
	}
	a.Closed = cutoff
	return deliveries, nil
}
