// Package registry wires the shipped router adapters into one registry.
//
// It lives in its own package because internal/adapters cannot import its own
// subpackages: adapters/generic and adapters/xiaomi both import adapters, so the
// dependency only points one way. A caller that wants "every adapter Lanory
// ships" imports this package; a caller that only needs the interfaces imports
// internal/adapters.
package registry

import (
	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/adapters/generic"
	"github.com/lanory/lanory/internal/adapters/omada"
	"github.com/lanory/lanory/internal/adapters/snapshot"
	"github.com/lanory/lanory/internal/adapters/snmpv3"
	"github.com/lanory/lanory/internal/adapters/xiaomi"
)

// New returns a registry with every adapter Lanory ships.
//
// Registering a vendor here
// does not change the behaviour of the others: each adapter is probed
// independently and an empty result is never an error.
func New() *adapters.Registry {
	r := adapters.NewRegistry()
	r.Register(generic.Name, generic.New)
	r.Register(xiaomi.Name, xiaomi.New)
	r.Register(omada.Name, omada.New)
	r.Register(snmpv3.Name, snmpv3.New)
	for _, vendor := range adapters.ExportVendors() {
		r.Register(vendor, snapshot.New)
	}
	return r
}

// Vendors lists the adapter vendors this build supports.
func Vendors() []string { return New().Vendors() }
