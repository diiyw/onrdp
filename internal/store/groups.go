package store

import (
	"slices"
	"strings"

	"onrdp/internal/i18n"
)

func (v *Vault) hasGroupLocked(name string) bool {
	return slices.Contains(v.data.Groups, name) || slices.ContainsFunc(v.data.Hosts, func(host Host) bool {
		return host.Group == name
	})
}

// SaveGroup creates a group when previous is empty, or renames the group and its hosts in one write.
func (v *Vault) SaveGroup(previous, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return i18n.NewError("请输入有效的分组名称")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if previous != "" && !v.hasGroupLocked(previous) {
		return i18n.NewError("该分组已不存在")
	}
	if previous == name {
		return nil
	}
	if v.hasGroupLocked(name) {
		return i18n.NewError("同名分组已存在")
	}
	before := v.data
	v.data.Groups = slices.Clone(before.Groups)
	if index := slices.Index(v.data.Groups, previous); index >= 0 {
		v.data.Groups[index] = name
	} else {
		v.data.Groups = append(v.data.Groups, name)
	}
	if previous != "" {
		v.data.Hosts = slices.Clone(before.Hosts)
		for index := range v.data.Hosts {
			if v.data.Hosts[index].Group == previous {
				v.data.Hosts[index].Group = name
			}
		}
	}
	if err := v.writeLocked(); err != nil {
		v.data = before
		return err
	}
	return nil
}

// MoveHostToGroup updates the current record. An empty group name removes the assignment.
func (v *Vault) MoveHostToGroup(id, group string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	index := slices.IndexFunc(v.data.Hosts, func(host Host) bool { return host.ID == id })
	if index < 0 || v.data.Hosts[index].Group == group || (group != "" && !v.hasGroupLocked(group)) {
		return false, nil
	}
	before := v.data
	previous := before.Hosts[index].Group
	v.data.Hosts = slices.Clone(before.Hosts)
	v.data.Hosts[index].Group = group
	// Keep a group discovered from host records available after its last host is dragged out.
	if previous != "" && !v.hasGroupLocked(previous) {
		v.data.Groups = append(slices.Clone(before.Groups), previous)
	}
	if err := v.writeLocked(); err != nil {
		v.data = before
		return false, err
	}
	return true, nil
}
