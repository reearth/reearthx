package accountproxy

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingDoer struct {
	req *http.Request
}

func (d *recordingDoer) Do(req *http.Request) (*http.Response, error) {
	d.req = req
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestHTTPClient_Do(t *testing.T) {
	t.Run("sets the bearer token", func(t *testing.T) {
		doer := &recordingDoer{}
		req, err := http.NewRequest(http.MethodPost, "http://example.com/api/graphql", nil)
		require.NoError(t, err)

		_, err = NewHTTPClient(doer, "tok").Do(req)

		require.NoError(t, err)
		require.NotNil(t, doer.req)
		assert.Equal(t, "Bearer tok", doer.req.Header.Get("Authorization"))
	})

	t.Run("keeps an existing Authorization header", func(t *testing.T) {
		doer := &recordingDoer{}
		req, err := http.NewRequest(http.MethodPost, "http://example.com/api/graphql", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer existing")

		_, err = NewHTTPClient(doer, "tok").Do(req)

		require.NoError(t, err)
		require.NotNil(t, doer.req)
		assert.Equal(t, "Bearer existing", doer.req.Header.Get("Authorization"))
	})
}
