package cdg

type CdgAvailability string

const (
	CdgNone    CdgAvailability = "none"
	CdgLoading CdgAvailability = "loading"
	CdgReady   CdgAvailability = "ready"
	CdgError   CdgAvailability = "error"
)

type CdgErrorCode string

const (
	CdgErrorMissing    CdgErrorCode = "missing"
	CdgErrorEmpty      CdgErrorCode = "empty"
	CdgErrorInvalid    CdgErrorCode = "invalid"
	CdgErrorReadFailed CdgErrorCode = "read_failed"
	CdgErrorZipFailed  CdgErrorCode = "zip_failed"
)

type CdgStatus struct {
	Availability        CdgAvailability `json:"availability"`
	SongID              *string         `json:"songId"`
	TransportGeneration *uint64         `json:"transportGeneration"`
	PacketCount         *int            `json:"packetCount"`
	ErrorCode           *CdgErrorCode   `json:"errorCode"`
}
