package service

import (
	barstore "corp.example/internal/shop/internal/bar/store" // want `domain "foo" imports store of domain "bar"`
)

var _ = barstore.S
