package model

type Playlist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SongCount int    `json:"song_count"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type PlaylistTrack struct {
	SongHash  string  `json:"song_hash"`
	AddedAt   int64   `json:"added_at"`
	SortOrder int64   `json:"sort_order"`
	Singer    *string `json:"singer"`
}
