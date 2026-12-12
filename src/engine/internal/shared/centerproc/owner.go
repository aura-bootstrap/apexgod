package centerproc

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"sync"

	"fengshen-slicer/engine/modelclient"
)

var processOwner struct {
	sync.Once
	id string
}

func ProcessOwnerID() string {
	processOwner.Do(func() {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			panic(err)
		}
		processOwner.id = hex.EncodeToString(raw[:])
	})
	return processOwner.id
}

func CanResumeOrphanedCenterJobs() bool {
	return canResumeOrphanedCenterJobs(centerProcessKillsCenterTree)
}

func canResumeOrphanedCenterJobs(killsCenterTree bool) bool {
	return killsCenterTree && strings.TrimSpace(os.Getenv(modelclient.BaseURLEnv)) == ""
}
