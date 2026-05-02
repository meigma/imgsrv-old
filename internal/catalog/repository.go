package catalog

import "context"

// JobRepository persists generic job state.
type JobRepository interface {
	GetJob(context.Context, JobID) (Job, error)
	SetJobState(context.Context, SetJobStateInput) (Job, error)
	FailJob(context.Context, FailJobInput) (Job, error)
	ListIncompleteJobs(context.Context) ([]Job, error)
}

// PublicationJobRepository persists publication-specific job state.
type PublicationJobRepository interface {
	CreatePublicationJob(context.Context, CreatePublicationJobInput) (PublicationJob, error)
	CreatePublicationJobWithSource(context.Context, CreatePublicationJobWithSourceInput) (PublicationJob, error)
	RecordPublicationSourceArtifact(
		context.Context,
		RecordPublicationSourceArtifactInput,
	) (AcceptedSourceArtifact, error)
	GetPublicationJob(context.Context, JobID) (PublicationJob, error)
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
	PublicationJobRepository
	VariantRepository
	ProjectionRepository
	PublicationRepository
}
