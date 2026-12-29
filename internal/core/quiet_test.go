package core_test

import "os"

func quiet() bool { return os.Getenv("NOVA_MEASURE") == "1" }
