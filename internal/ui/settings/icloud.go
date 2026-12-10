package settings

import "github.com/thedavidweng/openkara/internal/remote"

func remoteICloudDriveRoot() string { return remote.ICloudDriveRoot() }

func remoteICloudLibraryExists() bool { return remote.ICloudDriveLibraryExists() }
