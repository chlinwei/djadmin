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
	ID      string
	Stamp   int64
	Records []string
	Size    int
	Syscall bool
	Key     string
	Target  string
	Host    string
	EOE     bool
}

type archiveDocument struct {
	Message string `json:"message"`
	Event   string `json:"audit_archive_event"`
	Key     string `json:"audit_archive_key"`
	Host    string `json:"audit_archive_host_id"`
	DocID   string `json:"_djadmin_archive_id"`
}

type archiveAssembler struct {
	Groups   map[string]*archiveGroup
	Ended    map[string]int64
	High     int64
	Closed   int64
	Pending  int
	LastRead int64
	Late     int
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
	size := len(line) + 1
	if group.Size+size > archiveMaxEvent || a.Pending+size > archiveMaxPending || len(group.Records) >= archiveMaxRecords {
		return errors.New("audit archive exceeded the pending record limit")
	}
	group.Size += size
	a.Pending += size
	group.Records = append(group.Records, line)
	group.EOE = head[2] == "EOE"
	if head[2] != "SYSCALL" {
		return nil
	}
	if group.Syscall {
		return errors.New("audit archive found multiple SYSCALL records for one kernel event")
	}
	group.Syscall = true
	// Enriched auditd output appends interpreted fields after ASCII GS.
	// Only the kernel's exact, trailing SYSCALL key can select a route.
	raw, _, _ := strings.Cut(line[len(head[0]):], "\x1d")
	match := auditArchiveRecordKey.FindStringSubmatch(raw)
	if match == nil {
		return nil
	}
	if route, ok := state.Routes[match[1]]; ok && stamp > route.After {
		group.Key, group.Host = match[1], state.Host
		group.Target = archiveDestination(state.Host, state.Output, route.Stream)
	}
	return nil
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
				Event:   group.ID, Key: group.Key, Host: group.Host,
				DocID: archiveHash(fmt.Sprintf("%s\x00%s\x00%s", group.Target, identity, group.Key)),
			}
			deliveries = append(deliveries, archiveDelivery{group.Target, doc})
		}
	}
	a.Closed = cutoff
	return deliveries, nil
}
