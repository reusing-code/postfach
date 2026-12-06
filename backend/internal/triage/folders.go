package triage

import (
	"strings"

	"github.com/reusing-code/postfach/backend/internal/imapx"
)

// delimiterOf is the hierarchy delimiter of the server: INBOX's, else the
// first folder's; "" for a flat namespace.
func delimiterOf(folders []imapx.Folder) string {
	for _, f := range folders {
		if strings.EqualFold(f.Name, "INBOX") && f.Delimiter != "" {
			return f.Delimiter
		}
	}
	for _, f := range folders {
		if f.Delimiter != "" {
			return f.Delimiter
		}
	}
	return ""
}

// resolveTrash is the override, else the folder with the trash special-use
// attribute; "" when unknown. A Trash that is the INBOX counts as unknown.
func resolveTrash(override string, folders []imapx.Folder) string {
	name := strings.TrimSpace(override)
	if name == "" {
		for _, f := range folders {
			if f.Selectable && contains(f.SpecialUse, "trash") {
				name = f.Name
				break
			}
		}
	}
	if strings.EqualFold(name, "INBOX") {
		return ""
	}
	return name
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func folderSet(folders []imapx.Folder) map[string]bool {
	out := make(map[string]bool, len(folders))
	for _, f := range folders {
		out[f.Name] = true
	}
	return out
}
