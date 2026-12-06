package service

import (
	barapi "example/internal/bar/api"       // want `domain "foo" imports api of domain "bar"`
	barmodel "example/internal/bar/model"   // allowed: cross-domain via model
	barrepo "example/internal/bar/repo"     // want `domain "foo" imports repo of domain "bar"`
	barsvc "example/internal/bar/service"   // allowed: cross-domain via service
	barstore "example/internal/bar/store"   // want `domain "foo" imports store of domain "bar"`
	barworker "example/internal/bar/worker" // want `domain "foo" imports worker of domain "bar"`
)

var _ = barapi.A + barmodel.M + barrepo.R + barsvc.V + barstore.S + barworker.W
