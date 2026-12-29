// Package broker carries wake-ups for jobs that are already durable in SQL.
// An extra delivery or a missed wake-up never authorizes a provider request.
package broker

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

const queue = "relay.task.accepted"

// Run reconnects until cancellation. Do not log raw AMQP errors: connection
// and URI parsing failures can contain credentials.
func Run(ctx context.Context, pool *pgxpool.Pool, url string, wake chan<- struct{}) {
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		stage := session(ctx, pool, url, wake)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		log.Printf("broker: %s unavailable, reconnecting in %s", stage, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(15*time.Second, delay*2)
	}
}

func session(ctx context.Context, pool *pgxpool.Pool, url string, wake chan<- struct{}) string {
	conn, err := amqp.DialConfig(url, amqp.Config{Heartbeat: 10 * time.Second, Dial: amqp.DefaultDial(5 * time.Second)})
	if err != nil {
		return "connection"
	}
	defer func() { _ = conn.CloseDeadline(time.Now().Add(2 * time.Second)) }()
	pub, err := conn.Channel()
	if err != nil {
		return "publisher"
	}
	_, err = pub.QueueDeclare(queue, true, false, false, false, amqp.Table{"x-queue-type": "quorum"})
	if err != nil {
		return "quorum queue"
	}
	if err = pub.Confirm(false); err != nil {
		return "publisher confirms"
	}
	returns := pub.NotifyReturn(make(chan amqp.Return, 1))
	closed := pub.NotifyClose(make(chan *amqp.Error, 1))

	sub, err := conn.Channel()
	if err != nil || sub.Qos(16, 0, false) != nil {
		return "consumer channel"
	}
	deliveries, err := sub.Consume(queue, "", false, false, false, false, nil)
	if err != nil {
		return "consumer"
	}

	scan := time.NewTimer(0)
	defer scan.Stop()
	for {
		select {
		case <-ctx.Done():
			return "shutdown"
		case <-closed:
			return "publisher channel"
		case d, ok := <-deliveries:
			if !ok {
				return "consumer"
			}
			// T1 committed the job before creating this notification. Wake-ups
			// can coalesce; the periodic SQL scan is independent of RabbitMQ.
			select {
			case wake <- struct{}{}:
			default:
			}
			if d.Ack(false) != nil {
				return "consumer ack"
			}
		case <-scan.C:
			sent, err := publishNext(ctx, pool, pub, returns)
			if err != nil {
				return "outbox publish"
			}
			if sent {
				scan.Reset(0)
			} else {
				scan.Reset(350 * time.Millisecond)
			}
		}
	}
}

// Claim one due event in a short statement, then release the row lock before
// talking to RabbitMQ. An abandoned claim becomes due again. The claim number
// fences a late ACK after another worker took over.
const claim = `
WITH next_event AS (
  SELECT event_id FROM relay.outbox
  WHERE event_type='task.accepted' AND published_at IS NULL AND due_at<=now()
  ORDER BY due_at,event_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE relay.outbox o
SET tries=o.tries+1, due_at=clock_timestamp()+interval '30 seconds'
FROM next_event n WHERE o.event_id=n.event_id
RETURNING o.event_id::text, o.tries,
  json_build_object('event_id',o.event_id,'task_id',o.aggregate_id,'version',1)::text`

const mark = `
UPDATE relay.outbox SET published_at=clock_timestamp()
WHERE event_id=$1 AND event_type='task.accepted' AND tries=$2 AND published_at IS NULL`

func publishNext(ctx context.Context, pool *pgxpool.Pool, pub *amqp.Channel, returns <-chan amqp.Return) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var id, body string
	var attempt int
	err := pool.QueryRow(ctx, claim).Scan(&id, &attempt, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// The default exchange routes by queue name. Mandatory delivery gives
	// basic.return before basic.ack for an unroutable publish. There is only
	// one publish in flight, so any return invalidates this confirmation.
	confirmation, err := pub.PublishWithDeferredConfirmWithContext(ctx, "", queue, true, false, amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent,
		MessageId: id, Type: "task.accepted", Body: []byte(body),
	})
	if err != nil {
		return false, err
	}
	if confirmation == nil {
		return false, errors.New("publisher confirms disabled")
	}
	ack, err := confirmation.WaitContext(ctx)
	if err != nil {
		return false, err
	}
	if !ack {
		return false, errors.New("publisher nack")
	}
	select {
	case <-returns:
		return false, errors.New("publisher return or closed channel")
	default:
	}
	_, err = pool.Exec(ctx, mark, id, attempt)
	return true, err
}
