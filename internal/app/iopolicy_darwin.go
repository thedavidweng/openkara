package app

import (
	"github.com/ebitengine/purego"
)

const (
	iopolTypeVFSMaterializeDatalessFiles = 3
	iopolScopeProcess                    = 0
	iopolMaterializeDatalessFilesOn      = 2
)

func configureDatalessFileMaterialization() {
	handle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return
	}
	var setiopolicy func(int, int, int) int
	purego.RegisterLibFunc(&setiopolicy, handle, "setiopolicy_np")
	if setiopolicy != nil {
		setiopolicy(iopolTypeVFSMaterializeDatalessFiles, iopolScopeProcess, iopolMaterializeDatalessFilesOn)
	}
}
