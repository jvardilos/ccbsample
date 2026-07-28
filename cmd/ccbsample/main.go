package main

import (
	"fmt"
	"os"

	"github.com/joho/godotenv"
	"github.com/jvardilos/ccbapi"
)

func CCB() error {
	if err := godotenv.Load(); err != nil {
		return fmt.Errorf("loading .env: %w", err)
	}

	c := ccbapi.Credentials{
		Subdomain: os.Getenv("SUBDOMAIN"),
		Client:    os.Getenv("CLIENT_ID"),
		Secret:    os.Getenv("CLIENT_SECRET"),
	}

	t, err := ccbapi.Authorize(&c)
	if err != nil {
		return err
	}

	body, err := ccbapi.Call("GET", "individuals", t, &c)
	if err != nil {
		return err
	}

	fmt.Println(string(body)) // or json.Unmarshal if you'd like
	return nil
}

func main() {
	CCB()
}
