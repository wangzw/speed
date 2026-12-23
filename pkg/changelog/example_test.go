package changelog_test

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
)

// Order and Invoice are the named models the writer and reader examples use.
type Order struct {
	ID string
}

type Invoice struct {
	OrderID string
	Kind    string
}

// ExampleStream shows a module declaring the stream it writes and requiring
// the change log.
func ExampleStream() {
	_ = core.Module{
		Name:      "orders",
		Requires:  []core.Requirement{{Token: (*changelog.Log)(nil)}},
		Resources: []any{changelog.Stream{Name: "orders.changes", Retention: 30 * 24 * time.Hour}},
	}
}

// ExampleLog_Append shows a writer appending to a stream inside the
// transaction that makes its write.
func ExampleLog_Append() {
	var (
		ctx    = context.Background()
		reg    *core.Registry
		order  = Order{ID: "order-1"}
		placed = json.RawMessage(`{"status":"placed"}`)
	)
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		return
	}
	changes, err := core.Resolve[changelog.Log](reg)
	if err != nil {
		return
	}
	_ = database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&order).Error; err != nil {
			return err
		}
		_, err := changes.Append(tx, "orders.changes", changelog.Record{
			Kind: "order.placed",
			Key:  order.ID,
			Data: placed,
		})
		return err
	})
}

// ExamplePositions_Claim shows a reader claiming its position, reading,
// writing its result and committing the new position in one transaction.
func ExamplePositions_Claim() {
	var (
		ctx = context.Background()
		reg *core.Registry
	)
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		return
	}
	changes, err := core.Resolve[changelog.Log](reg)
	if err != nil {
		return
	}
	positions, err := core.Resolve[changelog.Positions](reg)
	if err != nil {
		return
	}
	_ = database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		pos, err := positions.Claim(tx, "billing.invoicer", "orders.changes")
		if err != nil {
			return err
		}
		page, err := changes.Read(tx, "orders.changes", pos, 100)
		if errors.Is(err, changelog.ErrBeforeFloor) {
			// Entries below page.Floor were removed; this reader restarts from
			// the oldest entry still kept.
			page, err = changes.Read(tx, "orders.changes", page.Floor-1, 100)
		}
		if err != nil {
			return err
		}
		for _, entry := range page.Entries {
			invoice := Invoice{OrderID: entry.Key, Kind: entry.Kind}
			if err := tx.Create(&invoice).Error; err != nil {
				return err
			}
		}
		return positions.Commit(tx, "billing.invoicer", "orders.changes", page.Next)
	})
}
