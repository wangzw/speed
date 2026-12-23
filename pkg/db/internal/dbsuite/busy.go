package dbsuite

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

// BusyCase is one write a lock-wait case runs while another connection holds the lock it needs.
type BusyCase struct {
	Name string
	Run  func() error
}

// BusyRefusals holds each case to the contract for a lock wait the engine gave up on: while another connection holds the lock, the write fails with isBusy, the driver's error stays reachable through driverOf and its text is the error's text, and no constraint sentinel is attached. hold takes the lock after the table and row exist and returns the function that gives it up.
func BusyRefusals(t *testing.T, handle *gorm.DB, hold func(t *testing.T) func(), cases []BusyCase,
	isBusy func(error) bool, driverOf func(error) error,
) {
	t.Helper()
	for _, statement := range []string{
		"CREATE TABLE busy_rows (id INTEGER PRIMARY KEY, n INTEGER)",
		"INSERT INTO busy_rows (id, n) VALUES (1, 0)",
	} {
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("creating the table the lock-wait cases write into: %v", err)
		}
	}
	release := hold(t)
	defer release()
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			err := c.Run()
			if err == nil {
				t.Fatal("the write went through while another connection held the lock it needs")
			}
			if !isBusy(err) {
				t.Errorf("the refused write reported %v, which does not carry ErrBusy", err)
			}
			driver := driverOf(err)
			if driver == nil {
				t.Errorf("the refusal no longer carries the driver's own error: %#v", err)
			} else if err.Error() != driver.Error() {
				t.Errorf("the refusal reads %q, want the driver's own text %q", err.Error(), driver.Error())
			}
			if errors.Is(err, gorm.ErrDuplicatedKey) || errors.Is(err, gorm.ErrForeignKeyViolated) {
				t.Errorf("the lock-wait refusal reports %v as well", err)
			}
		})
	}
}
