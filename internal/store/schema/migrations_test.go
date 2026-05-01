package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationsReturnsPortableSchemaInVersionOrder(t *testing.T) {
	migrations, err := Migrations()

	require.NoError(t, err)
	require.Len(t, migrations, 2)
	assert.Equal(t, int64(2), migrations[0].Version)
	assert.Equal(t, "catalog_schema", migrations[0].Name)
	assert.NotEmpty(t, migrations[0].Statements)
	assert.Len(t, migrations[0].Checksum, 64)
	assert.Equal(t, int64(3), migrations[1].Version)
	assert.Equal(t, "catalog_immutability_triggers", migrations[1].Name)
	assert.NotEmpty(t, migrations[1].Statements)
}

func TestParseUpStatementsKeepsStatementBlocksTogether(t *testing.T) {
	statements, err := ParseUpStatements(`-- +goose Up
CREATE TABLE one (id TEXT);
-- +goose StatementBegin
CREATE TRIGGER one_no_update
BEFORE UPDATE ON one
BEGIN
    SELECT RAISE(ABORT, 'nope');
END;
-- +goose StatementEnd
-- +goose Down
DROP TRIGGER one_no_update;
DROP TABLE one;
`)

	require.NoError(t, err)
	require.Len(t, statements, 2)
	assert.Equal(t, "CREATE TABLE one (id TEXT);", statements[0])
	assert.Contains(t, statements[1], "CREATE TRIGGER one_no_update")
	assert.Contains(t, statements[1], "END;")
}
