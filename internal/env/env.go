package env

import (
	"errors"
	"os"

	"github.com/joho/godotenv"
)

// Load loads .env from the current working directory without overriding
// already-set environment variables. Missing .env files are ignored.
func Load() error {
	err := godotenv.Load(".env")
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
