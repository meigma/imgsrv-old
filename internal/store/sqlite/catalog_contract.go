package sqlite

import "github.com/meigma/imgsrv/internal/catalog"

var _ catalog.Repository = (*Store)(nil)
