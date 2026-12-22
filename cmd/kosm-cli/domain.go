package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

const domainPollInterval = 10 * time.Second

func (c cli) prepareDomain(ctx context.Context, timeout time.Duration) error {
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(domainPollInterval)
	defer ticker.Stop()

	previous := ""
	for {
		instructions, err := c.domainInstructions(wait)
		if wait.Err() != nil {
			return fmt.Errorf("waiting for %s; rerun kosm deploy to resume: %w",
				c.manifest.Service.Domain, wait.Err())
		}

		if err != nil {
			return err
		}

		if instructions.Ready {
			return nil
		}

		message := formatDomainInstructions(instructions)
		if message != previous {
			_, err = fmt.Fprintln(os.Stdout, message)
			if err != nil {
				return fmt.Errorf("print domain instructions: %w", err)
			}

			previous = message
		}

		select {
		case <-wait.Done():
			return fmt.Errorf("waiting for %s; rerun kosm deploy to resume: %w",
				c.manifest.Service.Domain, wait.Err())
		case <-ticker.C:
		}
	}
}

func (c cli) domainInstructions(ctx context.Context) (api.DomainInstructions, error) {
	ctx, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	request := api.DomainRequest{Domain: c.manifest.Service.Domain}
	var instructions api.DomainInstructions
	err := c.remote.json(ctx, http.MethodPut, c.remotePath()+"/domain", request, &instructions)
	if err != nil {
		return instructions, fmt.Errorf("check domain: %w", err)
	}

	return instructions, nil
}

func formatDomainInstructions(instructions api.DomainInstructions) string {
	if instructions.TXTName != "" {
		return fmt.Sprintf(
			"Add this TXT record at your current DNS provider. Kosm is waiting for it.\n%s  TXT  %s",
			instructions.TXTName,
			instructions.TXTValue,
		)
	}

	return "Domain verified. Set these nameservers at your registrar. You can remove the TXT record.\n" +
		strings.Join(
			instructions.Nameservers,
			"\n",
		)
}
