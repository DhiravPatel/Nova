package dbs

import "flag"

var wanted = flag.String("databases", "", "services to install for real: all, or postgresql,mariadb,valkey,redis")
