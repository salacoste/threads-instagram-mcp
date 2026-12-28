package prodimport

import (
	_ "internal/testkit" // want `frozen-analyzer: testkit/metafake import in non-test code`
	_ "metafake"         // want `frozen-analyzer: testkit/metafake import in non-test code`
)
