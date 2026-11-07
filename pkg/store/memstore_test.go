package store_test

import (
	"testing"

	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/store/storetest"
)

func TestMemStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemStore() })
}
