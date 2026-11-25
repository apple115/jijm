package bot

import (
	_ "jijm/internal/hc"     // want `layerdep: L0:domain package "jijm/internal/bot" must not depend on L2:infra package "jijm/internal/hc"`
	_ "jijm/internal/review" // ok: L0 -> L0
)
