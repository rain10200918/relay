package starcreate

import "relay/internal/provider"

var _ provider.Client = (*Client)(nil)

func (c *Client) Build(q provider.Request) ([]byte, error) {
	return Build(q.Media, q.Model, q.RequestID, q.Prompt, q.Resolution, q.Aspect, q.Duration, q.Images, q.Videos, q.Audios)
}
