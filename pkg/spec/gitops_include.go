package spec

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/ghodss/yaml"
)

// includeKey marks a mapping as a reference to another YAML file. The mapping is
// replaced by that file's contents before any other GitOps parsing runs.
const includeKey = "include"

// pathKey marks a reference to a non-YAML file (a script, a profile, ...). It isn't
// read here, only resolved against the directory of the YAML file it's written in. Keys
// with another name that hold a file path are found through their `gitops:"file"` tag
// on GitOpsFile.
const pathKey = "path"

// includeExpander replaces every `include:` mapping in a parsed GitOps file with the
// contents of the file it points to, so the rest of the parser only ever sees the
// fully expanded document.
//
//	BaseItem := Include | Path | RealItem
//	Include  := { include: "file.yml" }   the file holds a RealItem or a list of them
//	Path     := { path: "file.sh" }       a non-YAML file, resolved but not read
//	RealItem := { key: Value, ... }       any key's Value can itself be a BaseItem
//	Sequence := [ BaseItem, ... ]         an Include whose file is a list adds its items in place
type includeExpander struct {
	// includeStack is the chain of files currently being expanded, used to stop
	// a file from including itself through some other file.
	includeStack []string

	// expandEnvironmentInIncludes is false when the caller runs env expansion on the
	// whole expanded document afterwards, so included files aren't expanded twice.
	expandEnvironmentInIncludes bool

	foundInclude bool
}

// expandIncludes runs on the top-level GitOps file, which has already had its env
// values expanded before it was parsed.
func expandIncludes(rawData map[string]any, filePath string) (map[string]any, error) {
	expander := &includeExpander{includeStack: []string{filePath}, expandEnvironmentInIncludes: true}

	expanded, err := expander.expandValue(rawData, reflect.TypeFor[GitOpsFile](), filepath.Dir(filePath), false)
	if err != nil {
		return nil, err
	}

	expandedMap, ok := expanded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must contain a mapping at the top level", filePath)
	}
	return expandedMap, nil
}

// ReadGitOpsYAMLFile reads a YAML file referenced by a `path:` key (policies, labels,
// software packages, ...) and expands any include in it. Callers still run env
// expansion and their own parsing on the returned bytes, as they did on the raw file.
// A file with no include, or one that isn't valid YAML, is returned as is. fileType is
// the Go type the file's contents unmarshal to, used to find keys that hold file paths.
func ReadGitOpsYAMLFile(filePath string, fileType reflect.Type) ([]byte, error) {
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	var rawValue any
	err = yaml.Unmarshal(fileBytes, &rawValue)
	if err != nil {
		return fileBytes, nil
	}

	expander := &includeExpander{includeStack: []string{filePath}, expandEnvironmentInIncludes: false}
	expanded, err := expander.expandValue(rawValue, fileType, filepath.Dir(filePath), false)
	if err != nil {
		return nil, fmt.Errorf("failed to expand includes in file %s: %w", filePath, err)
	}
	if !expander.foundInclude {
		return fileBytes, nil
	}
	return yaml.Marshal(expanded)
}

// --- walking the document ---

// expandValue expands any include inside value. valueType is the Go type value
// unmarshals to, or nil where GitOpsFile doesn't type it. currentDir is the directory of
// the YAML file value was written in, and insideIncludedFile is false only for the
// top-level file, whose file paths the existing parser already resolves.
func (e *includeExpander) expandValue(value any, valueType reflect.Type, currentDir string, insideIncludedFile bool) (any, error) {
	switch typedValue := value.(type) {
	case map[string]any:
		return e.expandMapping(typedValue, valueType, currentDir, insideIncludedFile)
	case []any:
		return e.expandSequence(typedValue, valueType, currentDir, insideIncludedFile)
	default:
		return value, nil
	}
}

func (e *includeExpander) expandMapping(mapping map[string]any, mappingType reflect.Type, currentDir string, insideIncludedFile bool) (any, error) {
	if _, hasInclude := mapping[includeKey]; hasInclude {
		return e.readInclude(mapping, mappingType, currentDir)
	}

	expandedMapping := make(map[string]any, len(mapping))
	for key, childValue := range mapping {
		childType, childTag := GitOpsChildType(mappingType, key)
		if insideIncludedFile && (key == pathKey || childTag.File) {
			expandedMapping[key] = resolvePathValue(childValue, currentDir)
			continue
		}

		expandedChild, err := e.expandValue(childValue, childType, currentDir, insideIncludedFile)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		expandedMapping[key] = expandedChild
	}
	return expandedMapping, nil
}

// expandSequence adds the items of an included list in place, so a sequence never
// ends up holding a nested list just because one of its items was an include.
func (e *includeExpander) expandSequence(sequence []any, sequenceType reflect.Type, currentDir string, insideIncludedFile bool) (any, error) {
	itemType := GitOpsItemType(sequenceType)
	expandedSequence := make([]any, 0, len(sequence))
	for index, item := range sequence {
		expandedItem, err := e.expandValue(item, itemType, currentDir, insideIncludedFile)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", index, err)
		}

		itemMapping, itemIsMapping := item.(map[string]any)
		_, itemIsInclude := itemMapping[includeKey]
		includedList, includedFileIsList := expandedItem.([]any)
		if itemIsMapping && itemIsInclude && includedFileIsList {
			expandedSequence = append(expandedSequence, includedList...)
			continue
		}
		expandedSequence = append(expandedSequence, expandedItem)
	}
	return expandedSequence, nil
}

// --- reading included files ---

func (e *includeExpander) readInclude(mapping map[string]any, valueType reflect.Type, currentDir string) (any, error) {
	if len(mapping) > 1 {
		return nil, fmt.Errorf("%q can't be combined with other keys in the same item", includeKey)
	}

	includeValue, ok := mapping[includeKey].(string)
	if !ok {
		return nil, fmt.Errorf("%q must be a file path", includeKey)
	}

	includedFilePath := resolveApplyRelativePath(currentDir, includeValue)
	if slices.Contains(e.includeStack, includedFilePath) {
		return nil, fmt.Errorf("include cycle: %v -> %s", e.includeStack, includedFilePath)
	}

	e.foundInclude = true

	fileBytes, err := os.ReadFile(includedFilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read included file %s: %w", includedFilePath, err)
	}

	if e.expandEnvironmentInIncludes {
		fileBytes, err = ExpandEnvBytes(fileBytes)
		if err != nil {
			return nil, fmt.Errorf("failed to expand environment in file %s: %w", includedFilePath, err)
		}
	}

	var includedValue any
	err = yaml.Unmarshal(fileBytes, &includedValue)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal included file %s: %w", includedFilePath, err)
	}

	// An include in place of one list item can hold a whole list of those items.
	_, includedValueIsList := includedValue.([]any)
	includedValueType := valueType
	if includedValueIsList && valueType != nil && valueType.Kind() != reflect.Slice {
		includedValueType = reflect.SliceOf(valueType)
	}

	e.includeStack = append(e.includeStack, includedFilePath)
	expandedValue, err := e.expandValue(includedValue, includedValueType, filepath.Dir(includedFilePath), true)
	e.includeStack = e.includeStack[:len(e.includeStack)-1]
	if err != nil {
		return nil, fmt.Errorf("in %s: %w", includedFilePath, err)
	}
	return expandedValue, nil
}

// resolvePathValue makes a `path:` value from an included file absolute, so it no
// longer depends on the directory of the top-level file once it's inlined.
func resolvePathValue(pathValue any, currentDir string) any {
	pathString, ok := pathValue.(string)
	if !ok {
		return pathValue
	}

	resolvedPath, err := filepath.Abs(resolveApplyRelativePath(currentDir, pathString))
	if err != nil {
		return pathValue
	}
	return resolvedPath
}
