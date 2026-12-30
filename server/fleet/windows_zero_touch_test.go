package fleet

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSSOSignInStartErrorInternal(t *testing.T) {
	// The metadata errors come wrapped in a BadRequestError, whose message is the public one.
	metadataErr := fmt.Errorf("create provider: %w", &BadRequestError{
		Message: "failed to parse metadata", InternalErr: errors.New("metadata server returned 500"),
	})
	for _, tc := range []struct {
		name  string
		cause error
		want  string
	}{
		{name: "no cause", want: ""},
		{name: "a plain cause", cause: errors.New("no host"), want: "no host"},
		{name: "a BadRequestError's cause", cause: metadataErr, want: "create provider: failed to parse metadata: metadata server returned 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &SSOSignInStartError{Message: "failed to get and parse IdP metadata", InternalErr: tc.cause}
			require.Equal(t, tc.want, err.Internal())
		})
	}
}
