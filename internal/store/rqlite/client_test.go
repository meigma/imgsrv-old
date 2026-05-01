package rqlite

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
)

func TestClientSendsBasicAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		username, password, ok := request.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "user", username)
		assert.Equal(t, "secret", password)
		assert.Equal(t, "/db/execute", request.URL.Path)

		response.Header().Set("Content-Type", "application/json")
		_, err := response.Write([]byte(`{"results":[{}]}`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	client, err := newClient(Config{
		URL:      server.URL,
		Username: "user",
		Password: "secret",
	})
	require.NoError(t, err)

	_, err = client.execute(context.Background(), false, []statement{sqlStatement("SELECT 1")})

	require.NoError(t, err)
}

func TestClientReturnsStatementErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		_, err := response.Write([]byte(`{"results":[{"error":"UNIQUE constraint failed"}]}`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	client, err := newClient(Config{URL: server.URL})
	require.NoError(t, err)

	_, err = client.execute(context.Background(), false, []statement{sqlStatement("INSERT")})

	var statementErr statementError
	require.Error(t, err)
	require.ErrorAs(t, err, &statementErr)
	assert.Contains(t, statementErr.Error(), "UNIQUE constraint failed")
}

func TestClientBuildsQueryEndpointWithTrailingSlash(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "/db/query", request.URL.Path)
		assert.Equal(t, "weak", request.URL.Query().Get("level"))
		assert.Contains(t, request.URL.Query(), "associative")

		response.Header().Set("Content-Type", "application/json")
		_, err := response.Write([]byte(`{"results":[{"rows":[{"value":1}]}]}`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	client, err := newClient(Config{URL: server.URL + "/"})
	require.NoError(t, err)

	rows, err := client.queryWeak(context.Background(), "SELECT 1 AS value")

	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, json.Number("1"), rows[0]["value"])
}

func TestColumnValuesAcceptJSONNumbers(t *testing.T) {
	row := map[string]any{
		"integer": json.Number("42"),
		"string":  json.Number("12345"),
	}

	integer, err := int64Value(row, "integer")
	require.NoError(t, err)
	assert.Equal(t, int64(42), integer)

	value, err := stringValue(row, "string")
	require.NoError(t, err)
	assert.Equal(t, "12345", value)
}

func TestMapRqliteConflictOnlyMapsConstraintErrors(t *testing.T) {
	constraintErr := mapRqliteConflict(
		statementError{index: 0, message: "UNIQUE constraint failed: publication_jobs.id"},
		"create publication job",
	)
	require.Error(t, constraintErr)
	require.ErrorIs(t, constraintErr, catalog.ErrConflict)

	syntaxErr := mapRqliteConflict(
		statementError{index: 0, message: `near "INSRT": syntax error`},
		"create publication job",
	)
	require.Error(t, syntaxErr)
	require.NotErrorIs(t, syntaxErr, catalog.ErrConflict)
	var statementErr statementError
	assert.ErrorAs(t, syntaxErr, &statementErr)
}
