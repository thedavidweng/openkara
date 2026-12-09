package model

type Playlist struct {
	ID        string
	Name      string
	SongCount int
	CreatedAt int64
	UpdatedAt int64
}

type PlaylistTrack struct {
	SongHash  string
	AddedAt   int64
	SortOrder int64
	Singer    *string
}
