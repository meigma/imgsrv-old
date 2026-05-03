package postgres

import (
	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

var _ catalog.Repository = (*Store)(nil)
var _ intake.Repository = (*Store)(nil)
