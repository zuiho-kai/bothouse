package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// wikiSetupLockWait: how long a wiki writer waits for another one. setup_wiki.py takes about 1 s a wiki and
// roleWikiRun gives one run 2 minutes; a wizard run makes the main wiki and one per role.
var wikiSetupLockWait = 3 * time.Minute

var wikiSetupMu sync.Mutex

// lockWikiSetup (#2716) serializes everything that writes the installed wiki programs (RoleWikiDir: template/,
// llmwiki/, setup_wiki.py) or makes wikis from them, across processes: the wizard's `bothouse setup apply` (run by
// the channel page) and a bridge starting at the same time (SyncRoleWikiPrograms) both rewrite the programs, and
// setup_wiki.py's copytree of template/ then met AtomicWriteFile's .tmp-* files, failed, and left a half-copied
// <data>/wiki that every later run refuses. Held in-process (mutex) and across processes (a file lock on
// <data>/.wiki-setup.lock). Callers never nest it. dataDir "" = nothing to lock.
func lockWikiSetup(dataDir string) (func(), error) {
	if dataDir == "" {
		return func() {}, nil
	}
	wikiSetupMu.Lock()
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		wikiSetupMu.Unlock()
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, ".wiki-setup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		wikiSetupMu.Unlock()
		return nil, err
	}
	deadline := time.Now().Add(wikiSetupLockWait)
	for {
		if tryLockFile(f) {
			break
		}
		if time.Now().After(deadline) {
			f.Close()
			wikiSetupMu.Unlock()
			return nil, fmt.Errorf("the wiki programs are busy in another bothouse process for over %s", wikiSetupLockWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return func() {
		unlockFile(f)
		f.Close()
		wikiSetupMu.Unlock()
	}, nil
}
