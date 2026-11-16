package deepseek

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIRequestMapsDeveloperRoleToSystem(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Messages: []dto.Message{
			{Role: "developer", Content: "follow these instructions"},
			{Role: "user", Content: "hello"},
			{Role: "system", Content: "stay concise"},
		},
	}

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, request)
	require.NoError(t, err)
	require.Same(t, request, converted)
	require.Equal(t, "system", request.Messages[0].Role)
	require.Equal(t, "user", request.Messages[1].Role)
	require.Equal(t, "system", request.Messages[2].Role)
}
