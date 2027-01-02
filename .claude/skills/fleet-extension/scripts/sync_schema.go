//go:build ignore

// Copies one fleetd table's schema/tables/<table>.yml into
// schema/osquery_fleet_schema.json and leaves every other entry as it is.
//
//	go run .claude/skills/fleet-extension/scripts/sync_schema.go <table>
//
// website/scripts/generate-merged-schema.js does the same for every table, but
// needs the website's npm packages and also pulls in unrelated upstream changes.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const jsonPath = "schema/osquery_fleet_schema.json"

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: sync_schema.go <table>   (from the root of the repo)")
	}
	table := os.Args[1]
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		log.Fatal(err)
	}
	var tables []json.RawMessage
	if err := json.Unmarshal(raw, &tables); err != nil {
		log.Fatal(err)
	}
	i, found := slices.BinarySearchFunc(tables, table, func(m json.RawMessage, name string) int {
		return strings.Compare(field(m, "name"), name)
	})
	if found {
		// An entry that isn't only defined by the YAML merges in osquery's own
		// columns, which this script doesn't do.
		if field(tables[i], "osqueryRepoUrl") != "" || bytes.Contains(tables[i], []byte(`"cacheable"`)) {
			log.Fatalf("%s is an osquery table: use website/scripts/generate-merged-schema.js", table)
		}
		tables = slices.Delete(tables, i, i+1)
	}
	entry, err := entryFromYAML(table)
	if err != nil {
		log.Fatalf("schema/tables/%s.yml: %s", table, err)
	}
	tables = slices.Insert(tables, i, json.RawMessage(entry))

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(tables); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, out.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("updated %s in %s\n", table, jsonPath)
}

func field(m json.RawMessage, key string) string {
	var obj map[string]any
	if err := json.Unmarshal(m, &obj); err != nil {
		log.Fatal(err)
	}
	s, _ := obj[key].(string)
	return s
}

func entryFromYAML(table string) ([]byte, error) {
	raw, err := os.ReadFile("schema/tables/" + table + ".yml")
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("not a YAML mapping")
	}
	lowercaseTypes(doc.Content[0])

	var b bytes.Buffer
	if err := writeJSON(&b, doc.Content[0]); err != nil {
		return nil, err
	}

	// Check the JSON and not the YAML: decoding YAML turns "description: 123" into a string.
	var t struct {
		Name, Description string
		Platforms         []string
		Evented           *bool
		Columns           []struct {
			Name, Description, Type string
			Required                *bool
		}
	}
	if err := json.Unmarshal(b.Bytes(), &t); err != nil {
		return nil, err
	}
	if err := checkKeyCase(b.Bytes()); err != nil {
		return nil, err
	}
	if t.Name != table || t.Description == "" || len(t.Platforms) == 0 || t.Evented == nil || len(t.Columns) == 0 {
		return nil, errors.New("name (matching the file), description, platforms, evented, and columns are required")
	}
	for _, c := range t.Columns {
		if c.Name == "" || c.Description == "" || c.Type == "" || c.Required == nil {
			return nil, fmt.Errorf("column %q needs a name, description, type, and required", c.Name)
		}
	}

	b.Truncate(b.Len() - 1)
	fmt.Fprintf(&b, `,"url":"https://fleetdm.com/tables/%[1]s","fleetRepoUrl":"https://github.com/fleetdm/fleet/blob/main/schema/tables/%[1]s.yml"}`, table)
	return b.Bytes(), nil
}

// checkKeyCase rejects keys such as "Description", which encoding/json accepts as
// "description" but the website's generator doesn't.
func checkKeyCase(entry []byte) error {
	var table map[string]any
	if err := json.Unmarshal(entry, &table); err != nil {
		return err
	}
	check := func(obj map[string]any, want ...string) error {
		for key := range obj {
			for _, w := range want {
				if key != w && strings.EqualFold(key, w) {
					return fmt.Errorf("%q must be spelled %q", key, w)
				}
			}
		}
		return nil
	}
	if err := check(table, "name", "description", "platforms", "evented", "columns"); err != nil {
		return err
	}
	columns, _ := table["columns"].([]any)
	for i, c := range columns {
		column, _ := c.(map[string]any)
		if err := check(column, "name", "description", "type", "required"); err != nil {
			return fmt.Errorf("column %d: %w", i+1, err)
		}
	}
	return nil
}

// lowercaseTypes changes column types to lowercase, as the website's generator does.
func lowercaseTypes(table *yaml.Node) {
	for i := 0; i < len(table.Content); i += 2 {
		if table.Content[i].Value != "columns" {
			continue
		}
		for _, column := range table.Content[i+1].Content {
			for j := 0; j+1 < len(column.Content); j += 2 {
				if column.Content[j].Value == "type" {
					column.Content[j+1].Value = strings.ToLower(column.Content[j+1].Value)
				}
			}
		}
	}
}

// writeJSON encodes a YAML node with its keys in the order they were written.
func writeJSON(b *bytes.Buffer, n *yaml.Node) error {
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		open, end, step := byte('{'), byte('}'), 2
		if n.Kind == yaml.SequenceNode {
			open, end, step = '[', ']', 1
		}
		b.WriteByte(open)
		for i := 0; i < len(n.Content); i += step {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeJSON(b, n.Content[i]); err != nil {
				return err
			}
			if step == 2 {
				b.WriteByte(':')
				if err := writeJSON(b, n.Content[i+1]); err != nil {
					return err
				}
			}
		}
		b.WriteByte(end)
		return nil
	default:
		var v any
		if err := n.Decode(&v); err != nil {
			return err
		}
		enc := json.NewEncoder(b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return err
		}
		b.Truncate(b.Len() - 1)
		return nil
	}
}
