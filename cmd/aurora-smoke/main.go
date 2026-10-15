// aurora-smoke is a private AWS integration runner, not a public API.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/appit-platform/appit/internal/awstest"
	"github.com/appit-platform/appit/internal/lambdaruntime"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--read" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		value, err := awstest.ReadTenant(ctx, os.Getenv("DATABASE_URL"))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(value)
		return
	}
	if err := lambdaruntime.Run(context.Background(), os.Getenv("AWS_LAMBDA_RUNTIME_API"), awstest.DatabaseHandler); err != nil {
		log.Fatal(err)
	}
}
