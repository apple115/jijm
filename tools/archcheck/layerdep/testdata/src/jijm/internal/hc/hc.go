package hc

import (
	_ "github.com/egoist/mygo" // want `layerdep: L2:infra package "jijm/internal/hc" must not import GUI framework "github.com/egoist/mygo"`
	_ "jijm/internal/app"      // want `layerdep: L2:infra package "jijm/internal/hc" must not depend on L3:delivery package "jijm/internal/app"`
)

type Client struct{}
