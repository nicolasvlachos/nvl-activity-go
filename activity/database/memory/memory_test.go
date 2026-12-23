package memory_test

import (
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/databasetest"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

func TestRepository(t *testing.T) {
	databasetest.Run(t, func(*testing.T) activity.Repository { return memory.New() })
}
