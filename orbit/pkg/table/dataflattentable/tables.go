// based on github.com/kolide/launcher/pkg/osquery/tables
package dataflattentable

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/docker/go-units"
	"github.com/fleetdm/fleet/v4/orbit/pkg/dataflatten"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/tablehelpers"
	"github.com/osquery/osquery-go"
	"github.com/osquery/osquery-go/plugin/table"
	"github.com/rs/zerolog"
)

type DataSourceType int

const (
	PlistType DataSourceType = iota + 1
	JsonType
	JsonlType
	ExecType
	XmlType
	IniType
	KeyValueType
)

type Table struct {
	logger    zerolog.Logger
	tableName string

	flattenFileFunc  func(string, ...dataflatten.FlattenOpts) ([]dataflatten.Row, error)
	flattenBytesFunc func([]byte, ...dataflatten.FlattenOpts) ([]dataflatten.Row, error)

	execArgs []string
	binDirs  []string

	keyValueSeparator string

	maxOutputBytes int // 0 means defaultMaxOutputBytes
}

// defaultMaxOutputBytes caps the estimated heap of one query's result rows. A
// path glob can match many files.
const defaultMaxOutputBytes = 100 * units.MiB

// AllTablePlugins is a helper to return all the expected flattening tables.
func AllTablePlugins(logger zerolog.Logger) []osquery.OsqueryPlugin {
	return []osquery.OsqueryPlugin{
		TablePlugin(logger, JsonType),
		TablePlugin(logger, XmlType),
		TablePlugin(logger, IniType),
		TablePlugin(logger, PlistType),
		TablePlugin(logger, JsonlType),
	}
}

func TablePlugin(logger zerolog.Logger, dataSourceType DataSourceType) osquery.OsqueryPlugin {
	columns := Columns(table.TextColumn("path"))

	t := &Table{
		logger: logger,
	}

	switch dataSourceType {
	case PlistType:
		t.flattenFileFunc = dataflatten.PlistFile
		t.tableName = "parse_plist"
	case JsonType:
		t.flattenFileFunc = dataflatten.JsonFile
		t.tableName = "parse_json"
	case JsonlType:
		t.flattenFileFunc = dataflatten.JsonlFile
		t.tableName = "parse_jsonl"
	case XmlType:
		t.flattenFileFunc = dataflatten.XmlFile
		t.tableName = "parse_xml"
	case IniType:
		t.flattenFileFunc = dataflatten.IniFile
		t.tableName = "parse_ini"
	default:
		panic("Unknown data source type")
	}

	return table.NewPlugin(t.tableName, columns, t.generate)
}

func (t *Table) generate(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
	var results []map[string]string
	outputBytes := 0
	maxOutputBytes := t.maxOutputBytes
	if maxOutputBytes == 0 {
		maxOutputBytes = defaultMaxOutputBytes
	}

	requestedPaths := tablehelpers.GetConstraints(queryContext, "path")
	if len(requestedPaths) == 0 {
		return results, fmt.Errorf("The %s table requires that you specify a single constraint for path", t.tableName)
	}

	for _, requestedPath := range requestedPaths {

		// We take globs in via the sql %, but glob needs *. So convert.
		filePaths, err := filepath.Glob(strings.ReplaceAll(requestedPath, `%`, `*`))
		if err != nil {
			return results, fmt.Errorf("bad glob: %w", err)
		}

		for _, filePath := range filePaths {
			for _, dataQuery := range tablehelpers.GetConstraints(queryContext, "query", tablehelpers.WithDefaults("*")) {
				rows, err := t.generatePath(filePath, dataQuery)
				// A file over a limit fails the query: skipping it would look like
				// a complete scan to a policy.
				if errors.Is(err, dataflatten.ErrLimit) {
					return nil, fmt.Errorf("%s: %w", filePath, err)
				}
				if err != nil {
					t.logger.Info().Err(err).Str("path", filePath).Msg("failed to get data for path")
					continue
				}

				rowData := map[string]string{"path": filePath}
				size := outputSize(rows, dataQuery, rowData)
				// Fail rather than return a partial result a policy could misread.
				if outputBytes+size > maxOutputBytes {
					return nil, fmt.Errorf("output exceeds maximum of %d bytes at %s", maxOutputBytes, filePath)
				}
				outputBytes += size
				results = append(results, ToMap(rows, dataQuery, rowData)...)
			}
		}
	}
	return results, nil
}

func (t *Table) generatePath(filePath string, dataQuery string) ([]dataflatten.Row, error) {
	flattenOpts := []dataflatten.FlattenOpts{
		dataflatten.WithLogger(t.logger),
		dataflatten.WithNestedPlist(),
		dataflatten.WithQuery(strings.Split(dataQuery, "/")),
	}

	data, err := t.flattenFileFunc(filePath, flattenOpts...)
	if err != nil {
		t.logger.Info().Err(err).Str("file", filePath).Msg("failure parsing file")
		return nil, fmt.Errorf("parsing data: %w", err)
	}

	return data, nil
}
