package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func (store *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return store.withTxOptions(ctx, nil, fn)
}

func (store *Store) withReadTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return store.withTxOptions(ctx, &sql.TxOptions{ReadOnly: true}, fn)
}

func (store *Store) withTxOptions(ctx context.Context, options *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := store.db.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("begin sqlite transaction: %w", err)
	}

	if err := fn(tx); err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("rollback sqlite transaction: %w", rollbackErr))
		}

		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sqlite transaction: %w", err)
	}

	return nil
}
