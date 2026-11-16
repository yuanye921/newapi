package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestShouldDisableChannelIgnoresLocalRequestErrors(t *testing.T) {
	previous := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previous })

	err := types.NewError(
		assertionError("request value has an incompatible type"),
		types.ErrorCodeInvalidRequest,
	)

	require.False(t, ShouldDisableChannel(err))
	require.True(t, ShouldDisableChannel(types.NewError(errors.New("channel failed"), types.ErrorCodeChannelParamOverrideInvalid)))
}

type assertionError string

func (e assertionError) Error() string { return string(e) }
