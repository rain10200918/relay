// Local-only passive sampler and duplicate outbox wake-up verifier.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const name = "relay.task.accepted"

func run() error {
	c, e := amqp.DialConfig("amqp://relay:relay-local-only@127.0.0.1:56890/", amqp.Config{Dial: amqp.DefaultDial(2 * time.Second)})
	if e != nil {
		return e
	}
	defer c.Close()
	ch, e := c.Channel()
	if e != nil {
		return e
	}
	defer ch.Close()
	q, e := ch.QueueInspect(name)
	if e != nil {
		return e
	}
	if len(os.Args) == 2 && os.Args[1] == "duplicate" {
		if e := ch.Confirm(false); e != nil {
			return e
		}
		body, err := os.ReadFile("/dev/stdin")
		if err != nil {
			return err
		}
		var ev struct {
			Event string `json:"event_id"`
			Task  string `json:"task_id"`
		}
		if json.Unmarshal(body, &ev) != nil || len(ev.Event) != 36 || len(ev.Task) != 36 {
			return fmt.Errorf("requires dedicated lab event")
		}
		for i := 0; i < 2; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			d, err := ch.PublishWithDeferredConfirmWithContext(ctx, "", name, true, false, amqp.Publishing{DeliveryMode: 2, ContentType: "application/json", MessageId: ev.Event, Body: body})
			if err != nil {
				cancel()
				return err
			}
			yes, err := d.WaitContext(ctx)
			cancel()
			if err != nil || !yes {
				return fmt.Errorf("unconfirmed")
			}
		}
		fmt.Println("2 confirmed")
		return nil
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]int{"ready": q.Messages, "consumers": q.Consumers})
}
func main() {
	if run() != nil {
		os.Exit(1)
	}
}
