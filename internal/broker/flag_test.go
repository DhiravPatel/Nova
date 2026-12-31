package broker

import "flag"

var engineName = flag.String("engine", "docker", "the engine for them: docker or podman")

var wanted = flag.String("databases", "", "real databases to try: all, or postgresql18,mysql8.4,…")
