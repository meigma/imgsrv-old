package catalog

// ProjectionImage is the read model used to generate simplestreams metadata.
type ProjectionImage struct {
	// Image is the published image variant.
	Image ImageVariant

	// Format is the qcow2 format exposed through Incus.
	Format ImageVariantFormat

	// IncusMaterialization is the simplestreams materialization for this image.
	IncusMaterialization IncusMaterialization

	// Aliases are the aliases currently targeting this image.
	Aliases []Alias
}
