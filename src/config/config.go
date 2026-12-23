package config

import (
	"log"
	"os"
	"reflect"

	"github.com/joho/godotenv"
)

type PackageNames map[string]struct {
	EOL struct{ Package string }
	CVE struct{ Package string }
}

type Config struct {
	APP_ENV         string `env:"APP_ENV"`
	API_TOKEN       string `env:"API_TOKEN"`
	LISTEN_PORT     string `env:"LISTEN_PORT"`
	REDIS_ADDR      string `env:"REDIS_ADDR"`
	REDIS_PORT      string `env:"REDIS_PORT"`
	REDIS_DBNO      string `env:"REDIS_DBNO"`
	TTL_SECONDS     string `env:"TTL_SECONDS"`
	CVE_TTL_SECONDS string `env:"CVE_TTL_SECONDS"`
	PACKAGE_NAMES   string `env:"PACKAGE_NAMES"`
}

var config *Config

func GetConfig() Config {
	return *config
}

func loadEnvFile() {
	log.Println("Loading .env file.")
	if err := godotenv.Load(".env"); err != nil {
		panic("Error loading .env file.")
	}
}

func init() {
	if _, found := os.LookupEnv("APP_ENV"); !found {
		loadEnvFile()
	}
	if _, found := os.LookupEnv("LISTEN_PORT"); !found {
		os.Setenv("LISTEN_PORT", "9101")
	}
	if _, found := os.LookupEnv("PACKAGE_NAMES"); !found {
		os.Setenv("PACKAGE_NAMES", "{}")
	}

	config = &Config{}
	refl := reflect.ValueOf(config).Elem()
	for i := 0; i < refl.NumField(); i++ {
		envName := refl.Type().Field(i).Tag.Get("env")
		envVal, found := os.LookupEnv(envName)
		if !found {
			panic("Environment [" + envName + "] not found.")
		}
		refl.Field(i).SetString(envVal)
	}
}
