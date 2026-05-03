package storage

import (
	"context"
	"io"
)

// ImageReader reads a pending or published image object.
type ImageReader interface {
	io.Reader
	io.Closer
}

// Store is the app-facing contract for shared image storage lifecycle state.
type Store interface {
	// AcceptUploadedImage copies a node-local completed upload into shared pending storage.
	AcceptUploadedImage(context.Context, AcceptUploadedImageInput) (PendingImage, error)

	// OpenPendingImage opens a shared pending image by durable reference.
	OpenPendingImage(context.Context, PendingImageRef) (ImageReader, PendingImage, error)

	// StatPendingImage returns metadata for a shared pending image by durable reference.
	StatPendingImage(context.Context, PendingImageRef) (PendingImage, error)

	// PublishPendingImage finalizes a shared pending image into immutable CAS storage.
	PublishPendingImage(context.Context, PublishPendingImageInput) (PublishedImage, error)

	// OpenPublishedImage opens an immutable CAS object by digest.
	OpenPublishedImage(context.Context, Digest) (ImageReader, PublishedImage, error)

	// StatPublishedImage returns metadata for an immutable CAS object by digest.
	StatPublishedImage(context.Context, Digest) (PublishedImage, error)

	// DeletePendingImage removes a shared pending image after publication or abandonment.
	DeletePendingImage(context.Context, PendingImageRef) error

	// Close releases store resources.
	Close() error
}
