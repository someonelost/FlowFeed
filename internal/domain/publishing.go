package domain

import "context"

// PublishingRepository accepts a stable identity per author. Conflicting reuse
// is an error, while identical retries return the same (possibly deleted) video.
type PublishingRepository interface {
	CreateVideoOnce(context.Context, Video, string) (Video, error)
}
