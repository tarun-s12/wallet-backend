package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"example.com/wallet/internal/wallet"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite has a single writer; serialize transactions on this connection.
	s := &Store{db: db}
	for _, stmt := range []string{
		`PRAGMA foreign_keys = ON`,
		`PRAGMA busy_timeout = 5000`,
		`CREATE TABLE IF NOT EXISTS accounts (id TEXT PRIMARY KEY, balance_paise INTEGER NOT NULL CHECK(balance_paise >= 0))`,
		`CREATE TABLE IF NOT EXISTS transfers (id TEXT PRIMARY KEY, from_account_id TEXT NOT NULL REFERENCES accounts(id), to_account_id TEXT NOT NULL REFERENCES accounts(id), amount_paise INTEGER NOT NULL CHECK(amount_paise > 0))`,
		`CREATE TABLE IF NOT EXISTS deposits (id TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id), amount_paise INTEGER NOT NULL CHECK(amount_paise > 0))`,
		`CREATE TABLE IF NOT EXISTS idempotency (key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, result_id TEXT NOT NULL, result_json TEXT NOT NULL DEFAULT '')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("initialize sqlite: %w", err)
		}
	}
	// Upgrade database files created before full idempotency responses were stored.
	var hasResultJSON int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('idempotency') WHERE name = 'result_json'`).Scan(&hasResultJSON); err != nil {
		db.Close()
		return nil, fmt.Errorf("inspect idempotency schema: %w", err)
	}
	if hasResultJSON == 0 {
		if _, err := db.ExecContext(ctx, `ALTER TABLE idempotency ADD COLUMN result_json TEXT NOT NULL DEFAULT ''`); err != nil {
			db.Close()
			return nil, fmt.Errorf("upgrade idempotency schema: %w", err)
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) CreateAccount(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO accounts(id, balance_paise) VALUES(?, 0)`, id)
	return err
}

func (s *Store) Account(ctx context.Context, id string) (wallet.Account, error) {
	var a wallet.Account
	err := s.db.QueryRowContext(ctx, `SELECT id, balance_paise FROM accounts WHERE id = ?`, id).Scan(&a.ID, &a.BalancePaise)
	if errors.Is(err, sql.ErrNoRows) {
		return wallet.Account{}, wallet.ErrNotFound
	}
	return a, err
}

func (s *Store) WithinTransaction(ctx context.Context, fn func(wallet.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&transaction{tx: tx}); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type transaction struct{ tx *sql.Tx }

func (t *transaction) Account(ctx context.Context, id string) (wallet.Account, error) {
	var a wallet.Account
	err := t.tx.QueryRowContext(ctx, `SELECT id, balance_paise FROM accounts WHERE id = ?`, id).Scan(&a.ID, &a.BalancePaise)
	if errors.Is(err, sql.ErrNoRows) {
		return wallet.Account{}, wallet.ErrNotFound
	}
	return a, err
}

func (t *transaction) SetBalance(ctx context.Context, id string, balance int64) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE accounts SET balance_paise = ? WHERE id = ?`, balance, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return wallet.ErrNotFound
	}
	return err
}

func (t *transaction) IdempotencyResult(ctx context.Context, key string) (string, string, string, bool, error) {
	var fingerprint, resultID, resultJSON string
	err := t.tx.QueryRowContext(ctx, `SELECT fingerprint, result_id, result_json FROM idempotency WHERE key = ?`, key).Scan(&fingerprint, &resultID, &resultJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", false, nil
	}
	return fingerprint, resultID, resultJSON, err == nil, err
}

func (t *transaction) SaveIdempotency(ctx context.Context, key, fingerprint, resultID, resultJSON string) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO idempotency(key, fingerprint, result_id, result_json) VALUES(?, ?, ?, ?)`, key, fingerprint, resultID, resultJSON)
	return err
}

func (t *transaction) SaveTransfer(ctx context.Context, v wallet.Transfer) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO transfers(id, from_account_id, to_account_id, amount_paise) VALUES(?, ?, ?, ?)`, v.ID, v.FromAccountID, v.ToAccountID, v.AmountPaise)
	return err
}

func (t *transaction) SaveDeposit(ctx context.Context, accountID string, amount int64) error {
	id, err := wallet.NewID()
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(ctx, `INSERT INTO deposits(id, account_id, amount_paise) VALUES(?, ?, ?)`, id, accountID, amount)
	return err
}
