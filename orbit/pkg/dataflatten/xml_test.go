package dataflatten

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func nestedXML(depth int) []byte {
	return []byte(strings.Repeat("<a>", depth) + "1" + strings.Repeat("</a>", depth))
}

// A regression here is a fatal stack overflow, which would kill the test
// binary, so the parse runs in a child process.
func TestXmlDeepNestingDoesNotCrash(t *testing.T) {
	if os.Getenv("DATAFLATTEN_DEEP_XML") == "1" {
		// The deepest document that fits under MaxFileSize, ~1.4M levels;
		// mxj overflows the stack from roughly 1.4M levels.
		_, err := Xml(nestedXML(MaxFileSize / len("<a></a>")))
		require.ErrorContains(t, err, "xml nesting exceeds maximum depth")
		return
	}
	t.Parallel()

	cmd := exec.Command(os.Args[0], "-test.run=^TestXmlDeepNestingDoesNotCrash$") //nolint:gosec // re-runs this test binary
	cmd.Env = append(os.Environ(), "DATAFLATTEN_DEEP_XML=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestXmlLimits(t *testing.T) {
	t.Parallel()

	_, err := Xml(nestedXML(MaxXMLDepth))
	require.NoError(t, err)

	_, err = Xml(nestedXML(MaxXMLDepth + 1))
	require.ErrorContains(t, err, "xml nesting exceeds maximum depth")

	siblings := func(n int) []byte { // n elements: the root plus n-1 children
		return []byte("<r>" + strings.Repeat("<a/>", n-1) + "</r>")
	}
	_, err = Xml(siblings(MaxXMLNodes))
	require.NoError(t, err)

	_, err = Xml(siblings(MaxXMLNodes + 1))
	require.ErrorContains(t, err, "xml exceeds maximum of")

	// mxj ignores what follows the root element, so the check must too.
	rows, err := Xml([]byte("<a>1</a><b"))
	require.NoError(t, err)
	require.Len(t, rows, 1)
}
