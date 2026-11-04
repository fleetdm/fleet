package spec

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/ghodss/yaml"
	"github.com/stretchr/testify/require"
)

// includeTestSourceDir is the output of `fleetctl generate-gitops` with its placeholders
// filled in so it parses cleanly. It's copied into a temp dir for every variant.
const includeTestSourceDir = "testdata/include_anywhere"

// includeTestCase parses topLevelFile while moving nodes out of editedFile, which is
// either the top-level file itself or a YAML file it references with `path:`.
// pathValuesDir is the directory the existing parser resolves `path:` values in
// editedFile from, when that isn't editedFile's own directory.
// editedFileType is the Go type editedFile unmarshals to, used to find its file paths.
type includeTestCase struct {
	topLevelFile   string
	editedFile     string
	editedFileType reflect.Type
	pathValuesDir  string
}

var includeTestCases = []includeTestCase{
	{topLevelFile: "default.yml", editedFile: "default.yml", editedFileType: reflect.TypeFor[GitOpsFile]()},
	{topLevelFile: "fleets/team-a-thumbsup.yml", editedFile: "fleets/team-a-thumbsup.yml", editedFileType: reflect.TypeFor[GitOpsFile]()},
	{topLevelFile: "fleets/unassigned.yml", editedFile: "fleets/unassigned.yml", editedFileType: reflect.TypeFor[GitOpsFile]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "fleets/workstations.yml", editedFileType: reflect.TypeFor[GitOpsFile]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/settings.yml", editedFileType: reflect.TypeFor[GitOpsFileFleetSettings]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/agent-options.yml", editedFileType: reflect.TypeFor[GitOpsFileAgentOptions]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/controls.yml", editedFileType: reflect.TypeFor[GitOpsFileControls](), pathValuesDir: "fleets"},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/policies.yml", editedFileType: reflect.TypeFor[[]GitOpsFilePolicy]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/reports.yml", editedFileType: reflect.TypeFor[[]Query]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/packages.yml", editedFileType: reflect.TypeFor[[]fleet.SoftwarePackageSpec]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/app-store-apps.yml", editedFileType: reflect.TypeFor[[]fleet.TeamSpecAppStoreApp]()},
	{topLevelFile: "fleets/workstations.yml", editedFile: "lib/workstations/fleet-maintained-apps.yml", editedFileType: reflect.TypeFor[[]fleet.MaintainedAppSpec]()},
}

// includeDirName is where every extracted node is written. It sits at a different
// depth than the edited files so relative paths inside it must be rebased.
const includeDirName = "lib/includes/nested"

func TestGitOpsIncludeAnywhere(t *testing.T) {
	for _, testCase := range includeTestCases {
		t.Run(testCase.editedFile, func(t *testing.T) {
			originalRoot := copyIncludeTestRepo(t)
			expectedResult := parseIncludeTestFile(t, originalRoot, testCase.topLevelFile, filepath.Dir(filepath.Join(originalRoot, testCase.editedFile)))
			require.False(t, strings.HasPrefix(expectedResult, "error: "), expectedResult)

			documentBytes, err := os.ReadFile(filepath.Join(originalRoot, testCase.editedFile))
			require.NoError(t, err)
			var document any
			err = yaml.Unmarshal(documentBytes, &document)
			require.NoError(t, err)

			filePathLocations := map[string]bool{}
			collectFilePathLocations(document, testCase.editedFileType, nil, filePathLocations)
			nodeLocations := collectNodeLocations(document, nil, filePathLocations)
			require.NotEmpty(t, nodeLocations)

			// move each node to its own included file, one at a time, the parsed result should not change
			for _, location := range nodeLocations {
				variantRoot := copyIncludeTestRepo(t)
				editedFilePath := filepath.Join(variantRoot, testCase.editedFile)
				extractor := newNodeExtractor(variantRoot, editedFilePath, testCase.pathValuesDir, filePathLocations)
				variantDocument := extractor.extractAt(cloneYAMLValue(document), location)
				writeYAMLFile(t, editedFilePath, variantDocument)

				gotResult := parseIncludeTestFile(t, variantRoot, testCase.topLevelFile, extractor.editedFileDir)
				require.Equal(t, expectedResult, gotResult, "node at %s", strings.Join(location, "."))
			}

			// move every list item of each sequence into one included list, the items should be added in place
			for _, location := range collectSequenceLocations(document, nil) {
				variantRoot := copyIncludeTestRepo(t)
				editedFilePath := filepath.Join(variantRoot, testCase.editedFile)
				extractor := newNodeExtractor(variantRoot, editedFilePath, testCase.pathValuesDir, filePathLocations)
				variantDocument := extractor.extractSequenceItemsAt(cloneYAMLValue(document), location)
				writeYAMLFile(t, editedFilePath, variantDocument)

				gotResult := parseIncludeTestFile(t, variantRoot, testCase.topLevelFile, extractor.editedFileDir)
				require.Equal(t, expectedResult, gotResult, "sequence at %s", strings.Join(location, "."))
			}

			// move every node to its own included file at once, so every include is nested in another, the parsed result should not change
			variantRoot := copyIncludeTestRepo(t)
			editedFilePath := filepath.Join(variantRoot, testCase.editedFile)
			extractor := newNodeExtractor(variantRoot, editedFilePath, testCase.pathValuesDir, filePathLocations)
			variantDocument := extractor.extractEverything(cloneYAMLValue(document), nil, extractor.editedFileDir)
			writeYAMLFile(t, editedFilePath, variantDocument)
			require.Greater(t, extractor.extractedCount, len(nodeLocations)/2)

			gotResult := parseIncludeTestFile(t, variantRoot, testCase.topLevelFile, extractor.editedFileDir)
			require.Equal(t, expectedResult, gotResult)
		})
	}
}

// --- parsing ---

// parseIncludeTestFile returns the parsed GitOps result (or its error) as JSON with
// the temp dir replaced, so results from two different copies of the repo compare equal.
func parseIncludeTestFile(t *testing.T, repoRoot string, relativeFilePath string, relativePathDirs ...string) string {
	filePath := filepath.Join(repoRoot, relativeFilePath)
	appConfig := &fleet.EnrichedAppConfig{}
	appConfig.License = &fleet.LicenseInfo{Tier: fleet.TierPremium}
	result, err := GitOpsFromFile(filePath, filepath.Dir(filePath), appConfig, nopLogf)
	if err != nil {
		return "error: " + strings.ReplaceAll(err.Error(), repoRoot, "ROOT")
	}

	resultBytes, err := json.Marshal(result)
	require.NoError(t, err)
	var resultValue any
	err = json.Unmarshal(resultBytes, &resultValue)
	require.NoError(t, err)

	normalizedBytes, err := json.MarshalIndent(normalizeRepoPaths(resultValue, repoRoot, append([]string{filepath.Dir(filePath)}, relativePathDirs...)), "", "  ")
	require.NoError(t, err)
	return string(normalizedBytes)
}

// normalizeRepoPaths writes every file path in the result as ROOT/... Paths the parser
// leaves relative, like end_user_license_agreement, are resolved from the first of
// relativePathDirs that has the file.
func normalizeRepoPaths(value any, repoRoot string, relativePathDirs []string) any {
	switch typedValue := value.(type) {
	case map[string]any:
		for key, childValue := range typedValue {
			typedValue[key] = normalizeRepoPaths(childValue, repoRoot, relativePathDirs)
		}
		return typedValue
	case []any:
		for index, childValue := range typedValue {
			typedValue[index] = normalizeRepoPaths(childValue, repoRoot, relativePathDirs)
		}
		return typedValue
	case string:
		if strings.HasPrefix(typedValue, repoRoot) {
			return "ROOT" + strings.TrimPrefix(filepath.Clean(typedValue), repoRoot)
		}
		if !strings.HasPrefix(typedValue, "./") && !strings.HasPrefix(typedValue, "../") {
			return typedValue
		}
		for _, relativePathDir := range relativePathDirs {
			resolvedPath := filepath.Join(relativePathDir, typedValue)
			_, err := os.Stat(resolvedPath)
			if err == nil {
				return "ROOT" + strings.TrimPrefix(resolvedPath, repoRoot)
			}
		}
		return typedValue
	default:
		return value
	}
}

// --- finding nodes ---

// collectNodeLocations lists every mapping value and sequence item in the document,
// as a list of keys and indexes from the root. File path values are left out since
// they are file references, not GitOps values.
func collectNodeLocations(value any, location []string, filePathLocations map[string]bool) [][]string {
	var locations [][]string
	switch typedValue := value.(type) {
	case map[string]any:
		for _, key := range sortedKeys(typedValue) {
			childLocation := appendLocation(location, key)
			if filePathLocations[locationKey(childLocation)] {
				continue
			}
			locations = append(locations, childLocation)
			locations = append(locations, collectNodeLocations(typedValue[key], childLocation, filePathLocations)...)
		}
	case []any:
		for index, item := range typedValue {
			childLocation := appendLocation(location, fmt.Sprint(index))
			locations = append(locations, childLocation)
			locations = append(locations, collectNodeLocations(item, childLocation, filePathLocations)...)
		}
	}
	return locations
}

// collectFilePathLocations records every value that holds a file path: a `path:` key or a
// key tagged `gitops:"file"` on GitOpsFile.
func collectFilePathLocations(value any, valueType reflect.Type, location []string, filePathLocations map[string]bool) {
	switch typedValue := value.(type) {
	case map[string]any:
		for key, childValue := range typedValue {
			childLocation := appendLocation(location, key)
			childType, childTag := GitOpsChildType(valueType, key)
			if key == pathKey || childTag.File {
				filePathLocations[locationKey(childLocation)] = true
				continue
			}
			collectFilePathLocations(childValue, childType, childLocation, filePathLocations)
		}
	case []any:
		itemType := GitOpsItemType(valueType)
		for index, item := range typedValue {
			collectFilePathLocations(item, itemType, appendLocation(location, fmt.Sprint(index)), filePathLocations)
		}
	}
}

func locationKey(location []string) string {
	return strings.Join(location, "\x00")
}

func collectSequenceLocations(value any, location []string) [][]string {
	var locations [][]string
	switch typedValue := value.(type) {
	case map[string]any:
		for _, key := range sortedKeys(typedValue) {
			locations = append(locations, collectSequenceLocations(typedValue[key], appendLocation(location, key))...)
		}
	case []any:
		if len(typedValue) > 1 {
			locations = append(locations, location)
		}
		for index, item := range typedValue {
			locations = append(locations, collectSequenceLocations(item, appendLocation(location, fmt.Sprint(index)))...)
		}
	}
	return locations
}

// --- writing variants ---

// nodeExtractor moves nodes out of a document into files under includeDirName and
// rewrites relative file paths in them so they point at the same files as before.
type nodeExtractor struct {
	repoRoot          string
	editedFileDir     string
	pathValuesDir     string
	filePathLocations map[string]bool
	extractedCount    int
}

func newNodeExtractor(repoRoot string, editedFilePath string, pathValuesDir string, filePathLocations map[string]bool) *nodeExtractor {
	extractor := &nodeExtractor{repoRoot: repoRoot, editedFileDir: filepath.Dir(editedFilePath), filePathLocations: filePathLocations}
	extractor.pathValuesDir = extractor.editedFileDir
	if pathValuesDir != "" {
		extractor.pathValuesDir = filepath.Join(repoRoot, pathValuesDir)
	}
	return extractor
}

func (e *nodeExtractor) extractAt(document any, location []string) any {
	return e.extractAtFrom(document, nil, location, false)
}

func (e *nodeExtractor) extractSequenceItemsAt(document any, location []string) any {
	return e.extractAtFrom(document, nil, location, true)
}

func (e *nodeExtractor) extractAtFrom(document any, walkedLocation []string, remainingLocation []string, wrapInList bool) any {
	if len(remainingLocation) == 0 {
		include := e.writeInclude(document, walkedLocation, e.editedFileDir)
		if wrapInList {
			return []any{include}
		}
		return include
	}

	nextLocation := appendLocation(walkedLocation, remainingLocation[0])
	switch typedValue := document.(type) {
	case map[string]any:
		typedValue[remainingLocation[0]] = e.extractAtFrom(typedValue[remainingLocation[0]], nextLocation, remainingLocation[1:], wrapInList)
		return typedValue
	case []any:
		var index int
		_, _ = fmt.Sscan(remainingLocation[0], &index)
		typedValue[index] = e.extractAtFrom(typedValue[index], nextLocation, remainingLocation[1:], wrapInList)
		return typedValue
	}
	return document
}

// extractEverything replaces every node with an include, starting from the leaves,
// so each included file in turn includes the files for its own children.
func (e *nodeExtractor) extractEverything(value any, location []string, parentFileDir string) any {
	isRoot := len(location) == 0
	ownFileDir := filepath.Join(e.repoRoot, includeDirName)
	if isRoot {
		ownFileDir = e.editedFileDir
	}

	switch typedValue := value.(type) {
	case map[string]any:
		for key, childValue := range typedValue {
			childLocation := appendLocation(location, key)
			if e.filePathLocations[locationKey(childLocation)] && !isRoot {
				typedValue[key] = rebaseRelativePath(childValue, e.pathValuesDir, ownFileDir)
				continue
			}
			if e.filePathLocations[locationKey(childLocation)] {
				continue
			}
			typedValue[key] = e.extractEverything(childValue, childLocation, ownFileDir)
		}
	case []any:
		for index, item := range typedValue {
			typedValue[index] = e.extractEverything(item, appendLocation(location, fmt.Sprint(index)), ownFileDir)
		}
	}
	if isRoot {
		return value
	}
	return e.writeIncludeWithoutRebase(value, parentFileDir)
}

// writeInclude writes value, found at location, to a new file under includeDirName and
// returns the include mapping that replaces it. Relative file paths are rebased.
func (e *nodeExtractor) writeInclude(value any, location []string, referencingDir string) any {
	includeDir := filepath.Join(e.repoRoot, includeDirName)
	rebasedValue := e.rebasePathValues(value, location, includeDir)
	return e.writeIncludeWithoutRebase(rebasedValue, referencingDir)
}

func (e *nodeExtractor) writeIncludeWithoutRebase(value any, referencingDir string) any {
	includeDir := filepath.Join(e.repoRoot, includeDirName)
	e.extractedCount++
	includeFilePath := filepath.Join(includeDir, fmt.Sprintf("node-%d.yml", e.extractedCount))
	valueBytes, err := yaml.Marshal(value)
	if err != nil {
		panic(err)
	}
	err = os.MkdirAll(includeDir, 0o755)
	if err != nil {
		panic(err)
	}
	err = os.WriteFile(includeFilePath, valueBytes, 0o644)
	if err != nil {
		panic(err)
	}

	relativeIncludePath, err := filepath.Rel(referencingDir, includeFilePath)
	if err != nil {
		panic(err)
	}
	return map[string]any{includeKey: relativeIncludePath}
}

func (e *nodeExtractor) rebasePathValues(value any, location []string, newDir string) any {
	switch typedValue := value.(type) {
	case map[string]any:
		for key, childValue := range typedValue {
			childLocation := appendLocation(location, key)
			if e.filePathLocations[locationKey(childLocation)] {
				typedValue[key] = rebaseRelativePath(childValue, e.pathValuesDir, newDir)
				continue
			}
			typedValue[key] = e.rebasePathValues(childValue, childLocation, newDir)
		}
	case []any:
		for index, item := range typedValue {
			typedValue[index] = e.rebasePathValues(item, appendLocation(location, fmt.Sprint(index)), newDir)
		}
	}
	return value
}

func rebaseRelativePath(pathValue any, originalDir string, newDir string) any {
	pathString, ok := pathValue.(string)
	if !ok || filepath.IsAbs(pathString) {
		return pathValue
	}
	rebasedPath, err := filepath.Rel(newDir, filepath.Join(originalDir, pathString))
	if err != nil {
		panic(err)
	}
	return rebasedPath
}

// --- small helpers ---

func copyIncludeTestRepo(t *testing.T) string {
	repoRoot := t.TempDir()
	err := os.CopyFS(repoRoot, os.DirFS(includeTestSourceDir))
	require.NoError(t, err)
	return repoRoot
}

func writeYAMLFile(t *testing.T, filePath string, value any) {
	valueBytes, err := yaml.Marshal(value)
	require.NoError(t, err)
	err = os.WriteFile(filePath, valueBytes, 0o644)
	require.NoError(t, err)
}

func cloneYAMLValue(value any) any {
	valueBytes, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var clonedValue any
	err = json.Unmarshal(valueBytes, &clonedValue)
	if err != nil {
		panic(err)
	}
	return clonedValue
}

func sortedKeys(mapping map[string]any) []string {
	keys := make([]string, 0, len(mapping))
	for key := range mapping {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func appendLocation(location []string, step string) []string {
	childLocation := make([]string, 0, len(location)+1)
	childLocation = append(childLocation, location...)
	return append(childLocation, step)
}
