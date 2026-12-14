package manifest

import (
	"maps"
	"slices"
)

// FilterForOffering returns the servers and tools an assembly can offer and
// the withheld tools grouped by reason. It returns new slices and never
// modifies servers or their Tools slices, preserves the order of kept servers
// and tools, and keeps a server whose tools all drop as an entry with zero
// tools. Dropped groups are ordered by reason ascending with tool names sorted
// ascending within each group; no drops yields no groups.
func FilterForOffering(servers []Server, offering Offering) (kept []Server, dropped []Dropped) {
	kept = make([]Server, 0, len(servers))
	reasons := make(map[string][]string)
	for _, server := range servers {
		tools := make([]Tool, 0, len(server.Tools))
		for _, tool := range server.Tools {
			if !tool.Tenanted {
				tools = append(tools, tool)
				continue
			}
			reason := offering.TenantedReason
			if reason == "" && offering.PathReason != nil {
				reason = offering.PathReason(tool.Method, tool.Path, tool.PathParams)
			}
			if reason == "" {
				tools = append(tools, tool)
				continue
			}
			reasons[reason] = append(reasons[reason], tool.Definition.Name)
		}
		kept = append(kept, Server{Name: server.Name, Tools: tools})
	}
	if len(reasons) == 0 {
		return kept, nil
	}
	order := slices.Sorted(maps.Keys(reasons))
	dropped = make([]Dropped, 0, len(order))
	for _, reason := range order {
		names := reasons[reason]
		slices.Sort(names)
		dropped = append(dropped, Dropped{Reason: reason, Tools: names})
	}
	return kept, dropped
}
