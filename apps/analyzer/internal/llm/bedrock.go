package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// Bedrock calls a model through Amazon Bedrock's Converse API. The credentials come from the AWS SDK's usual chain:
// a profile or environment variables on a laptop, Pod Identity in the cluster.
type Bedrock struct {
	client    *bedrockruntime.Client
	modelID   string
	maxTokens int32
}

// NewBedrock prepares a client for one model id: an inference profile such as eu.amazon.nova-lite-v1:0, so the
// request stays in the EU's regions.
func NewBedrock(ctx context.Context, region, modelID string, maxTokens int32) (*Bedrock, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("AWS configuration: %w", err)
	}
	return &Bedrock{client: bedrockruntime.NewFromConfig(cfg), modelID: modelID, maxTokens: maxTokens}, nil
}

// Ask sends one system prompt and one user message, temperature 0 (the same snapshot should give the same answer).
func (b *Bedrock) Ask(ctx context.Context, system, prompt string) (string, Usage, error) {
	out, err := b.client.Converse(ctx, &bedrockruntime.ConverseInput{
		ModelId: aws.String(b.modelID),
		System:  []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: system}},
		Messages: []types.Message{{
			Role:    types.ConversationRoleUser,
			Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: prompt}},
		}},
		InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(b.maxTokens), Temperature: aws.Float32(0)},
	})
	if err != nil {
		return "", Usage{}, fmt.Errorf("bedrock converse: %w", err)
	}
	var u Usage
	if out.Usage != nil {
		u = Usage{InputTokens: int(aws.ToInt32(out.Usage.InputTokens)), OutputTokens: int(aws.ToInt32(out.Usage.OutputTokens))}
	}
	msg, ok := out.Output.(*types.ConverseOutputMemberMessage)
	if !ok {
		return "", u, errors.New("bedrock converse: no message in the answer")
	}
	var text strings.Builder
	for _, block := range msg.Value.Content {
		if t, ok := block.(*types.ContentBlockMemberText); ok {
			text.WriteString(t.Value)
		}
	}
	return text.String(), u, nil
}
