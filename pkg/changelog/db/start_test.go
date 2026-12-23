package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core/coretest"
)

func startAfterInTx(t *testing.T, a *liveAssembly, stream string, after int64) error {
	t.Helper()
	return a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return a.starter.StartAfter(tx, stream, after)
	})
}

func assertStartErrStarted(t *testing.T, err error, stream string, last, after int64) {
	t.Helper()
	if !errors.Is(err, changelog.ErrStarted) {
		t.Errorf("StartAfter(%d) on stream %q gave %v, want an error wrapping ErrStarted", after, stream, err)
		return
	}
	if !containsAll(err.Error(), stream, fmt.Sprint(last), fmt.Sprint(after)) {
		t.Errorf("StartAfter(%d) on stream %q with last %d gave %q, want the error to name the stream, "+
			"last and after", after, stream, last, err)
	}
}

func assertStartPlainError(t *testing.T, err error, what string) {
	t.Helper()
	assertPlainError(t, err, what)
	if errors.Is(err, changelog.ErrStarted) {
		t.Errorf("%s returned %v, which wraps ErrStarted, want a plain error", what, err)
	}
}

func assertStartBeforeFloor(t *testing.T, a *liveAssembly, stream string, after, floor int64) {
	t.Helper()
	page, err := a.log.Read(a.database.DB(), stream, after, 10)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Errorf("Read(%d) on stream %q gave %v, want ErrBeforeFloor", after, stream, err)
		return
	}
	if page.Floor != floor || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("Read(%d) on stream %q returned %+v, want only Floor %d set", after, stream, page, floor)
	}
}

// assertStartAfterFreshStream starts a fresh stream after 5 and checks that Latest, reads and the
// next Append agree.
func assertStartAfterFreshStream(t *testing.T, a *liveAssembly, stream string) {
	t.Helper()
	if err := startAfterInTx(t, a, stream, 5); err != nil {
		t.Fatalf("starting stream %q after 5: %v", stream, err)
	}
	if latest, err := a.log.Latest(a.database.DB(), stream); err != nil || latest != 5 {
		t.Errorf("Latest of stream %q after starting at 5 is %d, %v, want 5, nil", stream, latest, err)
	}
	page := readPage(t, a.database, a.log, stream, 5, 10)
	if len(page.Entries) != 0 || page.Next != 5 || page.More || page.Floor != 6 {
		t.Errorf("Read(5) of stream %q after starting at 5 returned %+v, want empty Next 5 Floor 6", stream,
			page)
	}
	assertStartBeforeFloor(t, a, stream, 4, 6)
	assertStartBeforeFloor(t, a, stream, 0, 6)

	rec := changelog.Record{Kind: "k"}
	if pos := appendOne(t, a.database, a.log, stream, rec); pos != 6 {
		t.Errorf("the Append after starting stream %q at 5 got position %d, want 6", stream, pos)
	}
	page = readPage(t, a.database, a.log, stream, 5, 10)
	if len(page.Entries) != 1 || page.Entries[0].Position != 6 || page.Next != 6 || page.More ||
		page.Floor != 6 {
		t.Errorf("Read(5) of stream %q after the next Append returned entries %v Next %d More %v Floor %d, "+
			"want [6] 6 false 6", stream, positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}

// TestStartAfterFreshStream starts a fresh stream at 5 and reads around the new floor.
func TestStartAfterFreshStream(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	assertStartAfterFreshStream(t, a, "s")
}

// TestStartAfterAndAppendInOneTransaction appends after a start in the same transaction.
func TestStartAfterAndAppendInOneTransaction(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := a.starter.StartAfter(tx, "s", 5); err != nil {
			return err
		}
		pos, err := a.log.Append(tx, "s", rec)
		if err != nil {
			return err
		}
		if pos != 6 {
			t.Errorf("the Append after StartAfter(5) in the transaction got position %d, want 6", pos)
		}
		page, err := a.log.Read(tx, "s", 5, 10)
		if err != nil {
			return err
		}
		if len(page.Entries) != 1 || page.Entries[0].Position != 6 || page.Next != 6 || page.More ||
			page.Floor != 6 {
			t.Errorf("Read(5) in the transaction returned entries %v Next %d More %v Floor %d, want [6] 6 "+
				"false 6", positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("starting and appending in one transaction: %v", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 6 {
		t.Errorf("Latest after the transaction is %d, %v, want 6, nil", latest, err)
	}
}

// TestStartAfterRollsBackWithTransaction rolls a start back and checks the stream stays fresh.
func TestStartAfterRollsBackWithTransaction(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rolled := errors.New("roll this start back")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := a.starter.StartAfter(tx, "s", 5); err != nil {
			return err
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back start transaction returned %v, want its own error", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 0 {
		t.Errorf("Latest after the rollback is %d, %v, want 0, nil", latest, err)
	}
	page := readPage(t, a.database, a.log, "s", 0, 10)
	if len(page.Entries) != 0 || page.Next != 0 || page.More || page.Floor != 1 {
		t.Errorf("Read(0) after the rollback returned %+v, want empty Next 0 Floor 1", page)
	}
	if pos := appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k"}); pos != 1 {
		t.Errorf("the Append after the rollback got position %d, want 1", pos)
	}
}

// assertRefusedStartLeavesTxUsable checks a refused start leaves the stream unchanged and the
// transaction usable.
func assertRefusedStartLeavesTxUsable(t *testing.T, a *liveAssembly, stream string, last, after, floor,
	wantNext int64,
) {
	t.Helper()
	rec := changelog.Record{Kind: "k"}
	var (
		startErr   error
		inTxLatest int64
		latestErr  error
		inTxPage   changelog.Page
		readErr    error
		pos        int64
		appendErr  error
	)
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		startErr = a.starter.StartAfter(tx, stream, after)
		inTxLatest, latestErr = a.log.Latest(tx, stream)
		inTxPage, readErr = a.log.Read(tx, stream, last, 10)
		pos, appendErr = a.log.Append(tx, stream, rec)
		return appendErr
	})
	if err != nil {
		t.Fatalf("the transaction around a refused StartAfter(%d) on stream %q: %v", after, stream, err)
	}
	assertStartErrStarted(t, startErr, stream, last, after)
	if latestErr != nil || inTxLatest != last {
		t.Errorf("Latest in the transaction after the refused start is %d, %v, want %d, nil", inTxLatest,
			latestErr, last)
	}
	if readErr != nil {
		t.Errorf("Read(%d) in the transaction after the refused start gave %v", last, readErr)
	} else if inTxPage.Floor != floor || inTxPage.Next != last || inTxPage.More ||
		len(inTxPage.Entries) != 0 {
		t.Errorf("Read(%d) in the transaction after the refused start returned %+v, want empty Next %d "+
			"Floor %d", last, inTxPage, last, floor)
	}
	if pos != wantNext {
		t.Errorf("the Append after the refused start in the same transaction got position %d, want %d",
			pos, wantNext)
	}
}

// TestStartAfterRefusals checks refused starts leave the stream unchanged and the transaction usable.
func TestStartAfterRefusals(t *testing.T) {
	t.Run("stream with an entry asked above its Latest", func(t *testing.T) {
		a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
		if pos := appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k"}); pos != 1 {
			t.Fatalf("the first Append got position %d, want 1", pos)
		}
		assertRefusedStartLeavesTxUsable(t, a, "s", 1, 10, 1, 2)
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 2 {
			t.Errorf("Latest after the refused start and the Append is %d, %v, want 2, nil", latest, err)
		}
		page := readPage(t, a.database, a.log, "s", 1, 10)
		if len(page.Entries) != 1 || page.Entries[0].Position != 2 || page.Next != 2 || page.More ||
			page.Floor != 1 {
			t.Errorf("Read(1) after committing returned entries %v Next %d More %v Floor %d, want [2] 2 "+
				"false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
	})
	t.Run("stream started at 5 asked for 3", func(t *testing.T) {
		a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
		if err := startAfterInTx(t, a, "s", 5); err != nil {
			t.Fatalf("starting the stream at 5: %v", err)
		}
		assertRefusedStartLeavesTxUsable(t, a, "s", 5, 3, 6, 6)
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 6 {
			t.Errorf("Latest after the refused start and the Append is %d, %v, want 6, nil", latest, err)
		}
		page := readPage(t, a.database, a.log, "s", 5, 10)
		if len(page.Entries) != 1 || page.Entries[0].Position != 6 || page.Next != 6 || page.More ||
			page.Floor != 6 {
			t.Errorf("Read(5) after committing returned entries %v Next %d More %v Floor %d, want [6] 6 "+
				"false 6", positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
	})
}

// TestStartAfterNoOpAndStrictRefusal keeps a stream unchanged when after equals Latest and refuses
// raising a started stream.
func TestStartAfterNoOpAndStrictRefusal(t *testing.T) {
	a := startAssembly(t, sqliteSpec(
		changelog.Stream{Name: "started"},
		changelog.Stream{Name: "raised"},
		changelog.Stream{Name: "zero"},
		changelog.Stream{Name: "withEntry"},
	))
	if err := startAfterInTx(t, a, "started", 5); err != nil {
		t.Fatalf("starting the stream at 5: %v", err)
	}
	if err := startAfterInTx(t, a, "started", 5); err != nil {
		t.Errorf("StartAfter(5) on a stream at 5 returned %v, want nil", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "started"); err != nil || latest != 5 {
		t.Errorf("Latest after the no-op start is %d, %v, want 5, nil", latest, err)
	}
	if pos := appendOne(t, a.database, a.log, "started", changelog.Record{Kind: "k"}); pos != 6 {
		t.Errorf("the Append after the no-op start got position %d, want 6", pos)
	}

	if err := startAfterInTx(t, a, "raised", 5); err != nil {
		t.Fatalf("starting the second stream at 5: %v", err)
	}
	if err := startAfterInTx(t, a, "raised", 8); err == nil {
		t.Error("StartAfter(8) on a stream already at 5 returned nil, want ErrStarted")
	} else {
		assertStartErrStarted(t, err, "raised", 5, 8)
	}
	if latest, err := a.log.Latest(a.database.DB(), "raised"); err != nil || latest != 5 {
		t.Errorf("Latest after the refused raise is %d, %v, want 5, nil", latest, err)
	}
	if pos := appendOne(t, a.database, a.log, "raised", changelog.Record{Kind: "k"}); pos != 6 {
		t.Errorf("the Append after the refused raise got position %d, want 6", pos)
	}

	if err := startAfterInTx(t, a, "zero", 0); err != nil {
		t.Errorf("StartAfter(0) on a fresh stream returned %v, want nil", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "zero"); err != nil || latest != 0 {
		t.Errorf("Latest after StartAfter(0) is %d, %v, want 0, nil", latest, err)
	}

	if pos := appendOne(t, a.database, a.log, "withEntry", changelog.Record{Kind: "k"}); pos != 1 {
		t.Fatalf("the first Append to the fourth stream got position %d, want 1", pos)
	}
	if err := startAfterInTx(t, a, "withEntry", 1); err != nil {
		t.Errorf("StartAfter(1) on a stream with Latest 1 returned %v, want nil", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "withEntry"); err != nil || latest != 1 {
		t.Errorf("Latest after the no-op on the stream with an entry is %d, %v, want 1, nil", latest, err)
	}
	if pos := appendOne(t, a.database, a.log, "withEntry", changelog.Record{Kind: "k"}); pos != 2 {
		t.Errorf("the Append after the no-op on the stream with an entry got position %d, want 2", pos)
	}
}

// TestStartAfterRefusesARetentionEmptiedStream checks that a stream whose entries retention
// removed has a Latest above 0 and is refused.
func TestStartAfterRefusesARetentionEmptiedStream(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s", Retention: time.Hour}))
	rec := changelog.Record{Kind: "k"}
	for i := 0; i < 3; i++ {
		appendOne(t, a.database, a.log, "s", rec)
	}
	updateAt(t, a, "s", []int64{1, 2, 3}, time.Now().Add(-2*time.Hour).UnixMilli())
	a.log.(*store).sweepOnce(context.Background())
	if left := countEntries(t, a, "s"); left != 0 {
		t.Fatalf("after the sweep %d entries remain, want 0", left)
	}

	if err := startAfterInTx(t, a, "s", 8); err == nil {
		t.Error("StartAfter(8) on a retention-emptied stream returned nil, want ErrStarted")
	} else {
		assertStartErrStarted(t, err, "s", 3, 8)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 3 {
		t.Errorf("Latest after the refused start is %d, %v, want 3, nil", latest, err)
	}
	if err := startAfterInTx(t, a, "s", 3); err != nil {
		t.Errorf("StartAfter(3) at the retention-emptied stream's Latest returned %v, want nil", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 3 {
		t.Errorf("Latest after the no-op start is %d, %v, want 3, nil", latest, err)
	}
	page := readPage(t, a.database, a.log, "s", 3, 10)
	if len(page.Entries) != 0 || page.Next != 3 || page.More || page.Floor != 4 {
		t.Errorf("Read(3) after the refused start returned %+v, want empty Next 3 Floor 4", page)
	}
	assertStartBeforeFloor(t, a, "s", 2, 4)
	if pos := appendOne(t, a.database, a.log, "s", rec); pos != 4 {
		t.Errorf("the Append after the refused start got position %d, want 4", pos)
	}
}

// assertStartAfterSessionsAndArguments checks session, pool, stream and argument refusals leave
// the stream's Latest and Floor unchanged.
func assertStartAfterSessionsAndArguments(t *testing.T, a, b *liveAssembly, stream string) {
	t.Helper()
	handle := a.database.DB().WithContext(t.Context())
	derived := handle.Session(&gorm.Session{})
	assertUnchanged := func(what string) {
		t.Helper()
		if latest, err := a.log.Latest(a.database.DB(), stream); err != nil || latest != 0 {
			t.Errorf("Latest after %s is %d, %v, want 0, nil", what, latest, err)
		}
		page := readPage(t, a.database, a.log, stream, 0, 10)
		if len(page.Entries) != 0 || page.Next != 0 || page.More || page.Floor != 1 {
			t.Errorf("Read(0) after %s returned %+v, want empty Next 0 Floor 1", what, page)
		}
	}

	if err := a.starter.StartAfter(nil, stream, 5); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("StartAfter(nil) gave %v, want ErrNoTransaction", err)
	}
	assertUnchanged("StartAfter(nil)")
	if err := a.starter.StartAfter(nil, "missing", -1); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("StartAfter(nil, undeclared, -1) gave %v, want ErrNoTransaction first", err)
	}
	if err := a.starter.StartAfter(handle, stream, 5); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("StartAfter(handle) gave %v, want ErrNoTransaction", err)
	}
	assertUnchanged("StartAfter(handle)")
	if err := a.starter.StartAfter(derived, stream, 5); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("StartAfter(derived session) gave %v, want ErrNoTransaction", err)
	}
	assertUnchanged("StartAfter(derived session)")

	var otherErr error
	err := b.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		otherErr = a.starter.StartAfter(tx, stream, 5)
		return nil
	})
	if err != nil {
		t.Fatalf("running another assembly's transaction: %v", err)
	}
	if !errors.Is(otherErr, changelog.ErrOtherDatabase) {
		t.Errorf("StartAfter in another assembly's transaction gave %v, want ErrOtherDatabase", otherErr)
	}
	assertUnchanged("StartAfter in another assembly's transaction")

	var unknownErr, unknownNegativeErr, negativeErr, maxErr error
	err = a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		unknownErr = a.starter.StartAfter(tx, "missing", 5)
		unknownNegativeErr = a.starter.StartAfter(tx, "missing", -1)
		negativeErr = a.starter.StartAfter(tx, stream, -1)
		maxErr = a.starter.StartAfter(tx, stream, math.MaxInt64)
		return nil
	})
	if err != nil {
		t.Fatalf("running the refusal transaction: %v", err)
	}
	if !errors.Is(unknownErr, changelog.ErrUnknownStream) {
		t.Errorf("StartAfter on an undeclared stream gave %v, want ErrUnknownStream", unknownErr)
	}
	if !errors.Is(unknownNegativeErr, changelog.ErrUnknownStream) {
		t.Errorf("StartAfter(undeclared, -1) gave %v, want ErrUnknownStream before the negative argument",
			unknownNegativeErr)
	}
	assertStartPlainError(t, negativeErr, "StartAfter with after -1")
	if negativeErr != nil && !containsAll(negativeErr.Error(), stream, "-1") {
		t.Errorf("StartAfter with after -1 returned %q, want the error to name the stream and the value",
			negativeErr)
	}
	assertStartPlainError(t, maxErr, "StartAfter with after math.MaxInt64")
	if maxErr != nil && !containsAll(maxErr.Error(), stream, fmt.Sprint(int64(math.MaxInt64))) {
		t.Errorf("StartAfter with after math.MaxInt64 returned %q, want the error to name the stream "+
			"and the value", maxErr)
	}
	assertUnchanged("the refused argument checks")
}

// TestStartAfterSessionsAndArguments checks nil, non-transactional, foreign-pool, unknown-stream,
// negative-after and int64-maximum refusals on SQLite.
func TestStartAfterSessionsAndArguments(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "changelog.db")
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.dsn = dsn
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	assertStartAfterSessionsAndArguments(t, a, b, "s")
}

// TestStarterResolvesToTheLogInstance checks the capability resolves from the same instance as Log.
func TestStarterResolvesToTheLogInstance(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	if a.starter == nil {
		t.Fatal("Starter resolved to nil, want the instance Log is delivered from")
	}
	if any(a.starter) != any(a.log) {
		t.Errorf("Starter resolved to %T %p, want the instance Log is delivered from (%T %p)", a.starter,
			a.starter, a.log, a.log)
	}
}

// TestStartAfterAndAppendSerializeOnSQLite checks a start and an append on one fresh stream in
// separate transactions serialize.
func TestStartAfterAndAppendSerializeOnSQLite(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}

	type outcome struct {
		kind string
		pos  int64
		err  error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	go func() {
		<-start
		err := a.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
			return a.starter.StartAfter(tx, "s", 10)
		})
		results <- outcome{kind: "start", err: err}
	}()
	go func() {
		<-start
		var pos int64
		err := a.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
			var appendErr error
			pos, appendErr = a.log.Append(tx, "s", rec)
			return appendErr
		})
		results <- outcome{kind: "append", pos: pos, err: err}
	}()
	close(start)

	var startResult, appendResult outcome
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.kind == "start" {
				startResult = got
			} else {
				appendResult = got
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("timed out waiting for the concurrent start and append")
		}
	}

	if startResult.err == nil {
		if appendResult.err != nil || appendResult.pos != 11 {
			t.Fatalf("the Append beside a committed StartAfter(10) returned %d, %v, want 11, nil",
				appendResult.pos, appendResult.err)
		}
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 11 {
			t.Errorf("Latest is %d, %v, want 11, nil", latest, err)
		}
		page := readPage(t, a.database, a.log, "s", 10, 10)
		if len(page.Entries) != 1 || page.Entries[0].Position != 11 || page.Next != 11 || page.More ||
			page.Floor != 11 {
			t.Errorf("Read(10) after the serialized calls returned entries %v Next %d More %v Floor %d, "+
				"want [11] 11 false 11", positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
		return
	}
	if !errors.Is(startResult.err, changelog.ErrStarted) {
		t.Fatalf("StartAfter beside an Append gave %v, want ErrStarted or nil", startResult.err)
	}
	if appendResult.err != nil || appendResult.pos != 1 {
		t.Fatalf("the Append beside a refused StartAfter(10) returned %d, %v, want 1, nil",
			appendResult.pos, appendResult.err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 1 {
		t.Errorf("Latest is %d, %v, want 1, nil", latest, err)
	}
	page := readPage(t, a.database, a.log, "s", 0, 10)
	if len(page.Entries) != 1 || page.Entries[0].Position != 1 || page.Next != 1 || page.More ||
		page.Floor != 1 {
		t.Errorf("Read(0) after the serialized calls returned entries %v Next %d More %v Floor %d, want "+
			"[1] 1 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}
