package store_test

import (
	"testing"

	"github.com/appit-platform/appit/pkg/store"
	"github.com/appit-platform/appit/pkg/store/storetest"
)

func TestMemStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemStore() })
}
