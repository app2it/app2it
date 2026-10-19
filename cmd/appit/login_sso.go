package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/appit-platform/appit/pkg/client"
)

// runSSOLogin implements `appit login --sso`: appit's device flow
// (DECISIONS.md D33). The user approves this CLI in a browser signed in
// through the identity provider; the CLI receives a token that expires.
func runSSOLogin(apiURL string, openBrowser bool) error {
	api, err := client.Resolve(apiURL)
	if err != nil {
		return err
	}
	api.Token = "" // the device flow needs no credentials
	host, _ := os.Hostname()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	start, err := api.DeviceStart(ctx, "appit CLI on "+host)
	cancel()
	if err != nil {
		return fmt.Errorf("start single sign-on at %s: %w", api.BaseURL, err)
	}

	fmt.Printf("To sign in, open %s\nand confirm the code %s.\n", start.VerificationURIComplete, start.UserCode)
	if openBrowser && launchBrowser(start.VerificationURIComplete) == nil {
		fmt.Println("(Opened your browser.)")
	}
	fmt.Println("Waiting for approval…")

	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for time.Now().Before(deadline) {
		time.Sleep(interval)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		res, err := api.DeviceToken(ctx, start.DeviceCode)
		cancel()
		switch {
		case errors.Is(err, client.ErrAuthorizationPending):
			continue
		case errors.Is(err, client.ErrAccessDenied):
			return errors.New("sign-in was denied in the browser")
		case errors.Is(err, client.ErrExpiredToken):
			return errors.New("the sign-in code expired; run appit login --sso again")
		case err != nil:
			return err
		}
		path, err := client.DefaultCredentialsPath()
		if err != nil {
			return err
		}
		if err := client.SaveCredentials(path, client.Credentials{APIURL: api.BaseURL, Token: res.Token}); err != nil {
			return err
		}
		fmt.Printf("Logged in to %s as %s (until %s).\n", api.BaseURL, res.Email, res.ExpiresAt.Local().Format("Mon 15:04"))
		return nil
	}
	return errors.New("the sign-in code expired; run appit login --sso again")
}

// launchBrowser opens url with the desktop's default browser.
func launchBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return errors.New("unsupported platform")
	}
	return cmd.Start()
}
