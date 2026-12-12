package main

import (
	"fmt"

	"github.com/haiquand/drey/internal/version"
)

func main() {
	fmt.Println(version.Info("drey-desktop"))
}
