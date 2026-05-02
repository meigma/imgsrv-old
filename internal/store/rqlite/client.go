package rqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type client struct {
	baseURL    *url.URL
	httpClient *http.Client
	username   string
	password   string
}

type statement struct {
	sql  string
	args []any
}

type result struct {
	Error        string           `json:"error"`
	LastInsertID json.Number      `json:"last_insert_id"`
	RowsAffected json.Number      `json:"rows_affected"`
	Rows         []map[string]any `json:"rows"`
}

type response struct {
	Results []result `json:"results"`
}

type readConsistency string

const (
	readConsistencyWeak         readConsistency = "weak"
	readConsistencyLinearizable readConsistency = "linearizable"
)

type statementError struct {
	index   int
	message string
}

func (err statementError) Error() string {
	return fmt.Sprintf("rqlite statement %d failed: %s", err.index, err.message)
}

func newClient(config Config) (*client, error) {
	if config.URL == "" {
		return nil, errors.New("rqlite url is required")
	}

	parsed, err := url.Parse(config.URL)
	if err != nil {
		return nil, fmt.Errorf("parse rqlite url: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return nil, errors.New("rqlite url must include scheme and host")
	}

	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	return &client{
		baseURL:    parsed,
		httpClient: httpClient,
		username:   config.Username,
		password:   config.Password,
	}, nil
}

func sqlStatement(sql string, args ...any) statement {
	return statement{sql: sql, args: args}
}

func (client *client) execute(ctx context.Context, transaction bool, statements []statement) ([]result, error) {
	values := make(url.Values)
	if transaction {
		values.Set("transaction", "")
	}

	return client.do(ctx, "/db/execute", values, statements)
}

func (client *client) query(ctx context.Context, sql string, args ...any) ([]map[string]any, error) {
	return client.queryWithConsistency(ctx, readConsistencyLinearizable, sql, args...)
}

func (client *client) queryWeak(ctx context.Context, sql string, args ...any) ([]map[string]any, error) {
	return client.queryWithConsistency(ctx, readConsistencyWeak, sql, args...)
}

func (client *client) queryWithConsistency(
	ctx context.Context,
	consistency readConsistency,
	sql string,
	args ...any,
) ([]map[string]any, error) {
	values := make(url.Values)
	values.Set("level", string(consistency))
	values.Set("associative", "")

	results, err := client.do(ctx, "/db/query", values, []statement{sqlStatement(sql, args...)})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, fmt.Errorf("unexpected rqlite query result count %d", len(results))
	}

	return results[0].Rows, nil
}

func (client *client) do(
	ctx context.Context,
	endpoint string,
	values url.Values,
	statements []statement,
) ([]result, error) {
	payload := make([]any, 0, len(statements))
	for _, statement := range statements {
		if len(statement.args) == 0 {
			payload = append(payload, statement.sql)
			continue
		}

		item := make([]any, 0, len(statement.args)+1)
		item = append(item, statement.sql)
		item = append(item, statement.args...)
		payload = append(payload, item)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal rqlite request: %w", err)
	}

	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		client.endpoint(endpoint, values),
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, fmt.Errorf("build rqlite request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if client.username != "" || client.password != "" {
		request.SetBasicAuth(client.username, client.password)
	}

	httpResponse, err := client.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send rqlite request: %w", err)
	}
	defer httpResponse.Body.Close()

	if httpResponse.StatusCode < http.StatusOK || httpResponse.StatusCode >= http.StatusMultipleChoices {
		responseBody, _ := io.ReadAll(httpResponse.Body)
		return nil, fmt.Errorf("rqlite returned %s: %s", httpResponse.Status, strings.TrimSpace(string(responseBody)))
	}

	var payloadResponse response
	decoder := json.NewDecoder(httpResponse.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&payloadResponse); err != nil {
		return nil, fmt.Errorf("decode rqlite response: %w", err)
	}
	for index, result := range payloadResponse.Results {
		if result.Error != "" {
			return nil, statementError{index: index, message: result.Error}
		}
	}
	if len(payloadResponse.Results) != len(statements) {
		return nil, fmt.Errorf("unexpected rqlite result count %d for %d statements",
			len(payloadResponse.Results),
			len(statements),
		)
	}

	return payloadResponse.Results, nil
}

func (client *client) endpoint(endpoint string, values url.Values) string {
	target := *client.baseURL
	target.Path = strings.TrimRight(target.Path, "/") + endpoint
	if values != nil {
		target.RawQuery = values.Encode()
	}

	return target.String()
}

func resultRowsAffected(result result) (int64, error) {
	if result.RowsAffected == "" {
		return 0, nil
	}

	value, err := result.RowsAffected.Int64()
	if err != nil {
		return 0, fmt.Errorf("parse rows affected: %w", err)
	}

	return value, nil
}
