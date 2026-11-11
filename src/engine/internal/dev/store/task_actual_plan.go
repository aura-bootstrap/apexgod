package store

import (
	"fmt"
	"strconv"
)

const actualPlanKeyPrefix = "task_actual_plan_total:"

// SetActualPlanTotal persists the catalog-derived plan independently from
// Task.Target. Zero is valid and means analysis completed with no highlights.
func (b *TaskDB) SetActualPlanTotal(id int64, total int) error {
	if total < 0 {
		return fmt.Errorf("实际计划数不能为负数")
	}
	return b.SetKV(actualPlanKeyPrefix+strconv.FormatInt(id, 10), strconv.Itoa(total))
}

// ActualPlanTotal returns (value, true, nil) only after an actual plan exists.
func (b *TaskDB) ActualPlanTotal(id int64) (int, bool, error) {
	value, err := b.GetKV(actualPlanKeyPrefix + strconv.FormatInt(id, 10))
	if err != nil || value == "" {
		return 0, false, err
	}
	total, err := strconv.Atoi(value)
	if err != nil || total < 0 {
		return 0, false, fmt.Errorf("任务 %d 实际计划数损坏", id)
	}
	return total, true, nil
}

func (b *TaskDB) hydrateActualPlan(tk *Task) (*Task, error) {
	if tk == nil {
		return nil, nil
	}
	total, ok, err := b.ActualPlanTotal(tk.ID)
	if err != nil {
		return nil, err
	}
	if ok {
		tk.ActualPlanTotal = &total
	}
	return tk, nil
}

func (b *TaskDB) hydrateActualPlans(tasks []Task) ([]Task, error) {
	for i := range tasks {
		total, ok, err := b.ActualPlanTotal(tasks[i].ID)
		if err != nil {
			return tasks, err
		}
		if ok {
			value := total
			tasks[i].ActualPlanTotal = &value
		}
	}
	return tasks, nil
}
