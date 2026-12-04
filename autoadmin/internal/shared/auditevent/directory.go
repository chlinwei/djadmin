package auditevent

import (
	"cmp"
	"slices"
	"strconv"
)

const (
	FileRuleType        = "file"
	DirectoryRuleType   = "directory"
	PermissionRuleType  = "permission"
	SyscallRuleType     = "syscall"
	AccountConfigPreset = "account_config"
	FileOwnershipPreset = "file_ownership"
)

func SupportsRawEvents(ruleType string) bool {
	return ruleType == FileRuleType || ruleType == DirectoryRuleType || ruleType == PermissionRuleType || ruleType == SyscallRuleType
}

type DirectoryPath struct {
	Item     *int   `json:"item,omitempty"`
	Path     string `json:"path,omitempty"`
	NameType string `json:"name_type,omitempty"`
	Role     string `json:"role,omitempty"`
}

type DirectoryEvent struct {
	Action      string          `json:"action,omitempty"`
	PathRecords []DirectoryPath `json:"path_records"`
	Incomplete  bool            `json:"incomplete"`
}

func SummariesForRawRule(output, ruleType, preset string) []Summary {
	return summarize(output, ruleType, preset)
}

var directorySyscalls = map[string]map[string]string{
	"c000003e": {"76": "truncate", "77": "ftruncate", "83": "mkdir", "84": "rmdir", "85": "creat",
		"86": "link", "88": "symlink", "92": "chown", "93": "fchown", "94": "lchown", "133": "mknod",
		"258": "mkdirat", "259": "mknodat", "260": "fchownat", "265": "linkat", "266": "symlinkat",
		"280": "utimensat", "437": "openat2", "452": "fchmodat2"},
	"c00000b7": {"33": "mknodat", "34": "mkdirat", "36": "symlinkat", "37": "linkat", "45": "truncate",
		"46": "ftruncate", "54": "fchownat", "55": "fchown", "88": "utimensat", "437": "openat2", "452": "fchmodat2"},
}

func directoryPath(raw map[string]string) DirectoryPath {
	p := DirectoryPath{Path: encodedText(raw["name"]), NameType: text(raw["nametype"])}
	if item, err := strconv.Atoi(raw["item"]); err == nil && item >= 0 {
		p.Item = &item
	}
	return p
}

func describeDirectory(operation, itemCount string, syscallCount int, paths []DirectoryPath) *DirectoryEvent {
	if paths == nil {
		paths = []DirectoryPath{}
	}
	slices.SortStableFunc(paths, func(a, b DirectoryPath) int {
		switch {
		case a.Item == nil:
			if b.Item == nil {
				return 0
			}
			return 1
		case b.Item == nil:
			return -1
		default:
			return cmp.Compare(*a.Item, *b.Item)
		}
	})
	expected, err := strconv.Atoi(itemCount)
	event := &DirectoryEvent{PathRecords: paths, Incomplete: syscallCount != 1 || err != nil || expected < 1 || expected != len(paths)}
	var creates, deletes []int
	for i, path := range paths {
		if path.Item == nil || *path.Item != i || path.Path == "" || path.NameType == "" {
			event.Incomplete = true
		}
		switch path.NameType {
		case "CREATE":
			creates = append(creates, i)
		case "DELETE":
			deletes = append(deletes, i)
		}
	}
	if syscallCount != 1 {
		return event
	}
	switch operation {
	case "rename", "renameat", "renameat2":
		event.Action = "rename"
		// Overwrite, exchange and truncated events can have ambiguous
		// endpoints. Keep their recorded name types instead of guessing.
		if !event.Incomplete && len(creates) == 1 && len(deletes) == 1 && paths[creates[0]].Path != paths[deletes[0]].Path {
			paths[deletes[0]].Role, paths[creates[0]].Role = "source", "destination"
		} else {
			event.Incomplete = true
		}
	case "unlink", "unlinkat", "rmdir":
		event.Action = "delete"
	case "mkdir", "mkdirat", "mknod", "mknodat", "link", "linkat", "symlink", "symlinkat":
		event.Action = "create"
	case "open", "openat", "openat2", "open_write", "creat":
		if slices.ContainsFunc(paths, func(p DirectoryPath) bool { return p.NameType == "CREATE" && p.Path != "" }) {
			event.Action = "create"
		} else if operation == "open_write" || operation == "creat" {
			event.Action = "write_request"
		}
	case "truncate", "ftruncate":
		event.Action = "write_request"
	case "chmod", "fchmod", "fchmodat", "fchmodat2", "chown", "fchown", "fchownat", "lchown", "utimensat",
		"setxattr", "lsetxattr", "fsetxattr", "removexattr", "lremovexattr", "fremovexattr":
		event.Action = "attribute_change"
	}
	return event
}
