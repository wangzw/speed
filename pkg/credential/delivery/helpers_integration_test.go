//go:build integration

package delivery

import (
	dbpostgres "github.com/vislake/speed/pkg/db/postgres"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

func init() {
	engines = append(engines, engine{
		name:    "postgres",
		module:  dbpostgres.Module(),
		section: "postgres",
		locate:  pgtest.Acquire,
	})
}
