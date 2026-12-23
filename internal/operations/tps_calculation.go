package operations

import "github.com/oh-my-cpa/oh-my-cpa/internal/repository"

type TpsCalculationInfo struct {
	Mode repository.TpsCalculationMode `json:"mode"`
}
