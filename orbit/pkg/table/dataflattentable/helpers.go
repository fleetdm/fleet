// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflattentable

import (
	"github.com/fleetdm/fleet/v4/orbit/pkg/dataflatten"
	"github.com/osquery/osquery-go/plugin/table"
)

// ToMap is a helper function to convert Flatten output directly for
// consumption by osquery tables.
func ToMap(rows []dataflatten.Row, query string, rowData map[string]string) []map[string]string {
	results := make([]map[string]string, len(rows))

	for i, row := range rows {
		res := make(map[string]string, len(rowData)+5)
		for k, v := range rowData {
			res[k] = v
		}

		p, k := row.ParentKey("/")

		res["fullkey"] = row.StringPath("/")
		res["parent"] = p
		res["key"] = k
		res["value"] = row.Value
		res["query"] = query

		results[i] = res
	}

	return results
}

// rowOverheadBytes is the measured heap of one ToMap row besides its strings:
// the map and its entries.
const rowOverheadBytes = 340

// outputSize estimates the heap ToMap would use for rows, without building
// them: every row repeats its full path, so a small input can flatten to a huge
// output.
func outputSize(rows []dataflatten.Row, query string, rowData map[string]string) int {
	perRow := rowOverheadBytes + len(query)
	for _, v := range rowData {
		perRow += len(v)
	}

	size := 0
	for _, row := range rows {
		size += perRow + len(row.Value)
		if len(row.Path) == 0 {
			continue
		}
		pathLen := len(row.Path) - 1 // separators
		for _, p := range row.Path {
			pathLen += len(p)
		}
		key := len(row.Path[len(row.Path)-1])
		parent := 0
		if len(row.Path) > 1 {
			parent = pathLen - key - 1
		}
		size += pathLen + parent + key // fullkey, parent, key
	}
	return size
}

// Columns returns the standard data flatten columns, plus whatever
// ones have been provided as additional. This is syntantic sugar for
// dataflatten based tables.
func Columns(additional ...table.ColumnDefinition) []table.ColumnDefinition {
	columns := []table.ColumnDefinition{
		table.TextColumn("fullkey"),
		table.TextColumn("parent"),
		table.TextColumn("key"),
		table.TextColumn("value"),
		table.TextColumn("query"),
	}

	return append(columns, additional...)
}
