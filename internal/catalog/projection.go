package catalog

// ProjectionImage is the read model used to generate simplestreams metadata.
type ProjectionImage struct {
	// Image is the published image version.
	Image ImageVersion

	// Artifacts are the CAS-backed simplestreams artifacts for this image.
	Artifacts []ImageArtifact

	// Aliases are the aliases currently targeting this image.
	Aliases []Alias
}
