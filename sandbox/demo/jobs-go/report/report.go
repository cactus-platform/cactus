// Package report builds a report every hour, or when a message asks for one. It needs no SDK:
// comments declare the triggers, and a file the workflow.
package report

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Request asks for a report. A schedule sends none, so the city may be left out: omitempty says so.
type Request struct {
	City string `json:"city,omitempty"`
}

// Figures are what a report is made of.
type Figures struct {
	City  string `json:"city"`
	Sales int    `json:"sales"`
}

// Reports groups the functions, which share these options.
//
//cactus:controller prefix=reports visibility=project memory=256Mi
type Reports struct{}

// Collect gets the figures of a city.
//
//cactus:function retries=1 on_error=queue:failures
//cactus:cron @hourly
//cactus:queue reports
//cactus:http POST /collect
func (Reports) Collect(_ context.Context, in Request) (Figures, error) {
	if in.City == "" {
		in.City = "Paris"
	}
	if in.City == "Atlantis" {
		return Figures{}, errors.New("no figures from below the sea")
	}
	return Figures{City: in.City, Sales: 100 * len(in.City)}, nil
}

// Write turns figures into text.
//
//cactus:function
//cactus:http POST /write
func (Reports) Write(_ context.Context, in Figures) (map[string]string, error) {
	text := fmt.Sprintf("%s sold %d", strings.ToUpper(in.City), in.Sales)
	fmt.Println(text)
	return map[string]string{"text": text}, nil
}

// Failure is what on_error sends.
type Failure struct {
	Function string  `json:"function"`
	Input    Request `json:"input"`
	Error    struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Failed gets the reports that finally failed.
//
//cactus:function
//cactus:queue failures
func Failed(_ context.Context, in Failure) (any, error) {
	fmt.Printf("%s failed for %s: %s\n", in.Function, in.Input.City, in.Error.Message)
	return nil, nil
}
