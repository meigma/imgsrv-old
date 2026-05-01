package catalog

import "context"

// JobRepository persists publication job state.
type JobRepository interface {
	CreatePublicationJob(context.Context, CreatePublicationJobInput) (PublicationJob, error)
	RecordJobArtifact(context.Context, RecordJobArtifactInput) (JobArtifact, error)
	GetPublicationJob(context.Context, JobID) (PublicationJob, error)
	SetPublicationJobState(context.Context, SetPublicationJobStateInput) (PublicationJob, error)
	FailPublicationJob(context.Context, FailPublicationJobInput) (PublicationJob, error)
	ListIncompletePublicationJobs(context.Context) ([]PublicationJob, error)
}

// VariantRepository reads immutable image variants.
type VariantRepository interface {
	GetImageVariant(context.Context, ImageVariantID) (ImageVariant, error)
	GetImageVariantByIdentity(context.Context, VariantIdentity) (ImageVariant, error)
}

// ProjectionRepository reads catalog state for generated simplestreams metadata.
type ProjectionRepository interface {
	ListPublishedProjectionImages(context.Context) ([]ProjectionImage, error)
}

// PublicationRepository commits completed publication work.
type PublicationRepository interface {
	CompletePublication(context.Context, CompletePublicationInput) (ImageVariant, error)
}

// Repository groups the catalog operations needed by application adapters.
type Repository interface {
	JobRepository
	VariantRepository
	ProjectionRepository
	PublicationRepository
}
