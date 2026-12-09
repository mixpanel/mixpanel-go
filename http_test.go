package mixpanel

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerboseError(t *testing.T) {
	t.Run("no error occur", func(t *testing.T) {
		verboseApiErrorJson := `
	{
		"error": "",
		"status": 1
	}
	`

		err := parseVerboseApiError(strings.NewReader(verboseApiErrorJson))
		require.NoError(t, err)
	})

	t.Run("an error occur", func(t *testing.T) {
		verboseApiErrorJson := `
	{
		"error": "data, missing or empty",
		"status": 0
	}
	`

		err := parseVerboseApiError(strings.NewReader(verboseApiErrorJson))
		verboseError := &VerboseError{}
		require.ErrorAs(t, err, verboseError)
		require.Equal(t, "data, missing or empty", verboseError.Error())
	})
}

func TestHttpError(t *testing.T) {
	httpBody := strings.NewReader("http body")
	err := newHttpError(http.StatusTeapot, httpBody)

	genericHttpError := &HttpError{}
	require.ErrorAs(t, err, genericHttpError)
	require.Equal(t, http.StatusTeapot, genericHttpError.Status)
	require.Equal(t, "http body", genericHttpError.Body)

	require.ErrorIs(t, err, ErrUnexpectedStatus)
}

func TestProcessPeopleRequestResponse(t *testing.T) {
	t.Run("http 200 but code 0", func(t *testing.T) {
		response := &http.Response{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(`
			0
			`)),
		}

		err := processPeopleRequestResponse(response)
		require.Error(t, err)
	})

	t.Run("StatusUnauthorized", func(t *testing.T) {
		response := &http.Response{
			StatusCode: http.StatusUnauthorized,
			Body: io.NopCloser(strings.NewReader(`
			{
				"error": "string",
				"status": "error"
			}
			`)),
		}

		err := processPeopleRequestResponse(response)
		httpErr := &HttpError{}
		require.ErrorAs(t, err, httpErr)
		require.Equal(t, http.StatusUnauthorized, httpErr.Status)
	})

	t.Run("StatusForbidden", func(t *testing.T) {
		response := &http.Response{
			StatusCode: http.StatusForbidden,
			Body: io.NopCloser(strings.NewReader(`
			{
				"error": "string",
				"status": "error"
			}
			`)),
		}

		err := processPeopleRequestResponse(response)
		httpErr := &HttpError{}
		require.ErrorAs(t, err, httpErr)
		require.Equal(t, http.StatusForbidden, httpErr.Status)
	})

	t.Run("unknown code", func(t *testing.T) {
		response := &http.Response{
			StatusCode: http.StatusTeapot,
			Body: io.NopCloser(strings.NewReader(`
			{
				"error": "string",
				"status": "error"
			}
			`)),
		}

		err := processPeopleRequestResponse(response)
		httpErr := &HttpError{}
		require.ErrorAs(t, err, httpErr)
		require.Equal(t, http.StatusTeapot, httpErr.Status)
	})
}

func TestWriteDebugOmitsAuthorizationHeader(t *testing.T) {
	var out bytes.Buffer
	d := &debugHttpCalls{writer: &out}

	req, err := http.NewRequest(http.MethodPost, "https://api.mixpanel.com/import", strings.NewReader(`{"event":"test"}`))
	require.NoError(t, err)
	req.SetBasicAuth("service-account-user", "service-account-secret")

	require.NoError(t, d.writeDebug(req))

	dump := out.String()
	require.Contains(t, dump, "Authorization: [omitted]")
	require.NotContains(t, dump, "service-account-secret")
	require.Contains(t, dump, `{"event":"test"}`)

	// The request that is sent keeps its credentials and its body.
	user, pass, ok := req.BasicAuth()
	require.True(t, ok)
	require.Equal(t, "service-account-user", user)
	require.Equal(t, "service-account-secret", pass)

	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, `{"event":"test"}`, string(body))
}

func TestWriteDebugWithoutAuthorizationHeader(t *testing.T) {
	var out bytes.Buffer
	d := &debugHttpCalls{writer: &out}

	req, err := http.NewRequest(http.MethodPost, "https://api.mixpanel.com/track", strings.NewReader(`{}`))
	require.NoError(t, err)

	require.NoError(t, d.writeDebug(req))
	require.NotContains(t, out.String(), "Authorization")
}
