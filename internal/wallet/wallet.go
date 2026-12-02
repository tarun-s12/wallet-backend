package wallet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotFound         = errors.New("account not found")
	ErrInsufficient     = errors.New("insufficient funds")
	ErrInvalidAmount    = errors.New("amount must be positive")
	ErrIdempotencyReuse = errors.New("idempotency key was already used for a different request")
)

type Account struct {
	ID           string `json:"id"`
	BalancePaise int64  `json:"balance_paise"`
}

type Transfer struct {
	ID            string `json:"id"`
	FromAccountID string `json:"from_account_id"`
	ToAccountID   string `json:"to_account_id"`
	AmountPaise   int64  `json:"amount_paise"`
}

// Tx is the transaction-scoped persistence port used by the application service.
type Tx interface {
	Account(ctx context.Context, id string) (Account, error)
	SetBalance(ctx context.Context, id string, balance int64) error
	IdempotencyResult(ctx context.Context, key string) (fingerprint string, resultID string, resultJSON string, found bool, err error)
	SaveIdempotency(ctx context.Context, key, fingerprint, resultID, resultJSON string) error
	SaveTransfer(ctx context.Context, t Transfer) error
	SaveDeposit(ctx context.Context, accountID string, amount int64) error
}

type Store interface {
	CreateAccount(ctx context.Context, id string) error
	Account(ctx context.Context, id string) (Account, error)
	WithinTransaction(ctx context.Context, fn func(Tx) error) error
}

type Service struct{ store Store }

func NewID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	encoded := make([]byte, 36)
	hex.Encode(encoded[0:8], b[0:4])
	encoded[8] = '-'
	hex.Encode(encoded[9:13], b[4:6])
	encoded[13] = '-'
	hex.Encode(encoded[14:18], b[6:8])
	encoded[18] = '-'
	hex.Encode(encoded[19:23], b[8:10])
	encoded[23] = '-'
	hex.Encode(encoded[24:36], b[10:16])
	return string(encoded), nil
}

func NewService(store Store) *Service { return &Service{store: store} }

func (s *Service) CreateAccount(ctx context.Context, id string) (Account, error) {
	if strings.TrimSpace(id) == "" {
		return Account{}, fmt.Errorf("account id is required")
	}
	if err := s.store.CreateAccount(ctx, id); err != nil {
		return Account{}, err
	}
	return Account{ID: id}, nil
}

func (s *Service) GetBalance(ctx context.Context, id string) (Account, error) {
	return s.store.Account(ctx, id)
}

func (s *Service) Deposit(ctx context.Context, accountID string, amount int64, key string) (Account, error) {
	if amount <= 0 {
		return Account{}, ErrInvalidAmount
	}
	fingerprint := fmt.Sprintf("deposit|%s|%d", accountID, amount)
	var result Account
	err := s.store.WithinTransaction(ctx, func(tx Tx) error {
		if key != "" {
			oldFingerprint, _, resultJSON, found, err := tx.IdempotencyResult(ctx, key)
			if err != nil {
				return err
			}
			if found {
				if oldFingerprint != fingerprint {
					return ErrIdempotencyReuse
				}
				if resultJSON != "" {
					return json.Unmarshal([]byte(resultJSON), &result)
				}
				// Older database files did not store the original response.
				var err error
				result, err = tx.Account(ctx, accountID)
				return err
			}
		}
		account, err := tx.Account(ctx, accountID)
		if err != nil {
			return err
		}
		if account.BalancePaise > int64(^uint64(0)>>1)-amount {
			return fmt.Errorf("balance overflow")
		}
		account.BalancePaise += amount
		if err := tx.SetBalance(ctx, accountID, account.BalancePaise); err != nil {
			return err
		}
		if err := tx.SaveDeposit(ctx, accountID, amount); err != nil {
			return err
		}
		if key != "" {
			result = account
			payload, err := json.Marshal(result)
			if err != nil {
				return err
			}
			if err := tx.SaveIdempotency(ctx, key, fingerprint, accountID, string(payload)); err != nil {
				return err
			}
		}
		result = account
		return nil
	})
	return result, err
}

func (s *Service) Transfer(ctx context.Context, fromID, toID string, amount int64, key string) (Transfer, error) {
	if amount <= 0 {
		return Transfer{}, ErrInvalidAmount
	}
	if fromID == toID {
		return Transfer{}, fmt.Errorf("source and destination accounts must differ")
	}
	fingerprint := fmt.Sprintf("transfer|%s|%s|%d", fromID, toID, amount)
	transferID, err := NewID()
	if err != nil {
		return Transfer{}, err
	}
	var result Transfer
	err = s.store.WithinTransaction(ctx, func(tx Tx) error {
		if key != "" {
			oldFingerprint, resultID, resultJSON, found, err := tx.IdempotencyResult(ctx, key)
			if err != nil {
				return err
			}
			if found {
				if oldFingerprint != fingerprint {
					return ErrIdempotencyReuse
				}
				if resultJSON != "" {
					return json.Unmarshal([]byte(resultJSON), &result)
				}
				// Older database files did not store the full response.
				result = Transfer{ID: resultID, FromAccountID: fromID, ToAccountID: toID, AmountPaise: amount}
				return nil
			}
		}
		from, err := tx.Account(ctx, fromID)
		if err != nil {
			return err
		}
		to, err := tx.Account(ctx, toID)
		if err != nil {
			return err
		}
		if from.BalancePaise < amount {
			return ErrInsufficient
		}
		if to.BalancePaise > int64(^uint64(0)>>1)-amount {
			return fmt.Errorf("balance overflow")
		}
		from.BalancePaise -= amount
		to.BalancePaise += amount
		if err := tx.SetBalance(ctx, fromID, from.BalancePaise); err != nil {
			return err
		}
		if err := tx.SetBalance(ctx, toID, to.BalancePaise); err != nil {
			return err
		}
		result = Transfer{ID: transferID, FromAccountID: fromID, ToAccountID: toID, AmountPaise: amount}
		if err := tx.SaveTransfer(ctx, result); err != nil {
			return err
		}
		if key != "" {
			payload, err := json.Marshal(result)
			if err != nil {
				return err
			}
			if err := tx.SaveIdempotency(ctx, key, fingerprint, result.ID, string(payload)); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}
