package service

import barapi "example/internal/bar/api" // want `domain "foo" imports api of domain "bar"`

var _ = barapi.A
