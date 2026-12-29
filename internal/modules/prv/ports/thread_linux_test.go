package ports

import "runtime"

func runtimeLock() { runtime.LockOSThread() }
