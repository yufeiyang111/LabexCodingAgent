package applier

import (
	"encoding/json"
)

// 向量文件里，字段有「缺省」「显式 null」「有值」三种状态：
//
//	{ "beforeContent": "A" }  → 覆盖为 "A"
//	{ "beforeContent": null } → 覆盖为 null
//	{ }                       → 使用 defaults
//
// Go 的 *string 只有两种状态（nil / 非 nil），「缺省」与「显式 null」都会得到 nil，
// 导致向量里写 null 的条目被静默套上 defaults——测试看着通过，实际测的是另一组输入。
// 这两个类型靠 UnmarshalJSON 只在该键存在时被调用这一点，把三态还原出来。

// presentString 保留「键是否出现」与「值为 null 与否」。
type presentString struct {
	Set   bool
	Value *string
}

func (p *presentString) UnmarshalJSON(data []byte) error {
	p.Set = true
	if string(data) == "null" {
		p.Value = nil
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	p.Value = &value
	return nil
}

// presentBool 同上，用于 exists / delivered / beforeExisted。
type presentBool struct {
	Set   bool
	Value *bool
}

func (p *presentBool) UnmarshalJSON(data []byte) error {
	p.Set = true
	if string(data) == "null" {
		p.Value = nil
		return nil
	}
	var value bool
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	p.Value = &value
	return nil
}
