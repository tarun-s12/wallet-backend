package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"example.com/wallet/internal/sqlite"
	"example.com/wallet/internal/wallet"
)

func openStore(t *testing.T, path string) (*sqlite.Store, *wallet.Service) {
	t.Helper()
	store, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, wallet.NewService(store)
}

func account(t *testing.T, svc *wallet.Service) string {
	t.Helper()
	id, err := wallet.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAccount(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTransferSucceeds(t *testing.T) {
	_, svc := openStore(t, filepath.Join(t.TempDir(), "wallet.db"))
	ctx := context.Background()
	from, to := account(t, svc), account(t, svc)
	if _, err := svc.Deposit(ctx, from, 1000, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Transfer(ctx, from, to, 650, ""); err != nil {
		t.Fatal(err)
	}
	sender, _ := svc.GetBalance(ctx, from)
	receiver, _ := svc.GetBalance(ctx, to)
	if sender.BalancePaise != 350 || receiver.BalancePaise != 650 {
		t.Fatalf("balances = %d, %d; want 350, 650", sender.BalancePaise, receiver.BalancePaise)
	}
}

func TestTransferInsufficientFundsIsRefusedWithoutChanges(t *testing.T) {
	_, svc := openStore(t, filepath.Join(t.TempDir(), "wallet.db"))
	ctx := context.Background()
	from, to := account(t, svc), account(t, svc)
	if _, err := svc.Deposit(ctx, from, 100, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Transfer(ctx, from, to, 101, ""); !errors.Is(err, wallet.ErrInsufficient) {
		t.Fatalf("error = %v; want insufficient funds", err)
	}
	sender, _ := svc.GetBalance(ctx, from)
	receiver, _ := svc.GetBalance(ctx, to)
	if sender.BalancePaise != 100 || receiver.BalancePaise != 0 {
		t.Fatalf("refused transfer changed balances: %d, %d", sender.BalancePaise, receiver.BalancePaise)
	}
}

func TestIdempotencyAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wallet.db")
	store, svc := openStore(t, path)
	ctx := context.Background()
	from, to := account(t, svc), account(t, svc)
	if _, err := svc.Deposit(ctx, from, 1000, "seed"); err != nil {
		t.Fatal(err)
	}
	originalDeposit, err := svc.Deposit(ctx, from, 1000, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if originalDeposit.BalancePaise != 1000 {
		t.Fatalf("deposit replay balance = %d; want original 1000", originalDeposit.BalancePaise)
	}
	one, err := svc.Transfer(ctx, from, to, 250, "once")
	if err != nil {
		t.Fatal(err)
	}
	two, err := svc.Transfer(ctx, from, to, 250, "once")
	if err != nil {
		t.Fatal(err)
	}
	if one.ID != two.ID {
		t.Fatalf("idempotent transfer IDs differ: %s != %s", one.ID, two.ID)
	}
	if _, err := svc.Transfer(ctx, from, to, 251, "once"); !errors.Is(err, wallet.ErrIdempotencyReuse) {
		t.Fatalf("error = %v; want key reuse error", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store2, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	svc2 := wallet.NewService(store2)
	sender, err := svc2.GetBalance(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := svc2.GetBalance(ctx, to)
	if err != nil {
		t.Fatal(err)
	}
	if sender.BalancePaise != 750 || receiver.BalancePaise != 250 {
		t.Fatalf("restarted balances = %d, %d; want 750, 250", sender.BalancePaise, receiver.BalancePaise)
	}
	depositReplay, err := svc2.Deposit(ctx, from, 1000, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if depositReplay.BalancePaise != 1000 {
		t.Fatalf("deposit replay after restart balance = %d; want original 1000", depositReplay.BalancePaise)
	}
	if _, err := svc2.Transfer(ctx, from, to, 250, "once"); err != nil {
		t.Fatal(err)
	}
	sender, _ = svc2.GetBalance(ctx, from)
	if sender.BalancePaise != 750 {
		t.Fatalf("retry after restart applied twice: sender balance %d", sender.BalancePaise)
	}
}

func TestMigratesExistingIdempotencyTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-wallet.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE idempotency (key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, result_id TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := wallet.NewService(store)
	id := account(t, svc)
	first, err := svc.Deposit(context.Background(), id, 25, "after-migration")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Deposit(context.Background(), id, 5, "later-change"); err != nil {
		t.Fatal(err)
	}
	replay, err := svc.Deposit(context.Background(), id, 25, "after-migration")
	if err != nil {
		t.Fatal(err)
	}
	if replay != first {
		t.Fatalf("migrated idempotency replay = %+v; want original %+v", replay, first)
	}
}

func TestConcurrentTransfersConserveFunds(t *testing.T) {
	_, svc := openStore(t, filepath.Join(t.TempDir(), "wallet.db"))
	ctx := context.Background()
	ids := []string{account(t, svc), account(t, svc), account(t, svc)}
	if _, err := svc.Deposit(ctx, ids[0], 10000, ""); err != nil {
		t.Fatal(err)
	}
	const workers, amount = 40, int64(75)
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			from, to := ids[i%len(ids)], ids[(i+1)%len(ids)]
			_, err := svc.Transfer(ctx, from, to, amount, "")
			if err != nil && !errors.Is(err, wallet.ErrInsufficient) {
				errCh <- fmt.Errorf("transfer %d: %w", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	var total int64
	for _, id := range ids {
		a, err := svc.GetBalance(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if a.BalancePaise < 0 {
			t.Fatalf("account %s has negative balance %d", id, a.BalancePaise)
		}
		total += a.BalancePaise
	}
	if total != 10000 {
		t.Fatalf("total funds = %d; want 10000", total)
	}
}
