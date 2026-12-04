# approval-param-snapshot

批准确认请求的**参数快照与差异裁决器**（Go 1.27，仅标准库）。

批准单上的 `refund/amount` 是 `3000`，执行参数里同一位置可能是 `3000.0`、
`3000.011` 或字符串 `"3000"`。本包把批准参数冻结成快照，按一份路径策略
比较执行参数，给出确定性的差异列表与批准人预览，明确裁决哪些属于
“批准的这一版”、哪些不算。本包只覆盖参数快照与差异展示，不含审批流程。

## 数据约定

参数是 `encoding/json` 以 `json.Decoder.UseNumber()` 解码得到的值：

- `null` → `nil`；布尔 → `bool`；数字 → `json.Number`（保留原文）；
  字符串 → `string`；数组 → `[]any`；对象 → `map[string]any`。
- 类型只有六类：`null`、`bool`、`number`、`string`、`array`、`object`。
  两边类型不同即 `type_changed`（数字与字符串即使字面相同也算，
  `null` 与数字也算）。
- 数字按精确十进制数值比较（`3000`、`3000.0`、`3e3` 相等），全程使用
  `math/big.Rat`，不经过浮点数；容差判断同样精确，
  `|旧-新| <= 容差` 才通过（边界包含）。

## 路径与策略

路径用 `/` 分段；数组下标是十进制数字段（`items/0/qty`）；某一段为
`*` 时匹配任意一个数组下标，不匹配对象键。规则对路径下的整棵子树有效。

```go
type Policy struct {
    Ignore    []string            // 忽略：比较与展示中都视为不存在（含新增/删除）
    Secret    []string            // 保密：照常参与比较，值不出现在展示文字里
    Set       []string            // 集合：路径必须是数组，按多重集合比较（不看次序）
    Tolerance map[string]string   // 路径 -> 十进制非负绝对容差，仅两边都是数字时生效
}
```

- 同一位置同时命中 `ignore` 与 `secret` 时按 `ignore` 处理。
- `set` 元素相等性：数字按数值、对象不计键序、不套用容差；元素内部命中
  `ignore` 的位置在相等判断时当作不存在，命中 `secret` 的位置照常参与。
- 集合配对：批准侧按下标升序遍历未配对元素，与执行侧下标最小的未配对
  相等元素配对；剩余批准元素记 `removed`（路径用批准侧下标），剩余执行
  元素记 `added`（路径用执行侧下标）。
- `NewSnapshot` 返回策略错误的两种情形：`set` 规则在批准参数中命中的
  位置不是数组；容差为负或不是十进制数。执行侧在 `set` 路径上不是数组时
  按普通值比较，成为 `type_changed`，不再走集合逻辑。

## API

```go
import "approval-param-snapshot" // 包名 snapshot

snap, err := snapshot.NewSnapshot(params, policy) // 内部深拷贝并编译策略
if err != nil { /* 策略错误 */ }

diffs := snap.Check(execParams)   // []snapshot.Diff；空切片表示一致
lines := snap.Preview()           // 批准人预览，每行 "path: value"
```

也提供包级函数 `snapshot.Check(snap, exec)`、`snapshot.Preview(snap)`
以及构造别名 `snapshot.New(params, policy)`。

```go
type Diff struct {
    Path string // 实际出现差异的斜杠路径
    Kind string // added | removed | changed | type_changed
    Text string // 固定格式展示文字
}
```

`Check` 不修改快照与入参；同一份输入重复调用得到逐字相同的列表。
`NewSnapshot` 之后调用方修改原参数映射或策略容差，都不影响快照与后续结果。

## 展示格式

- 普通差异：`路径: 旧值 -> 新值`，箭头为半角 ` -> `；
  `added` 旧值位置与 `removed` 新值位置写作半角 `(无)`。
  例：`refund/amount: 3000 -> 3000.011`、
  `items/2: (无) -> {"qty":1,"sku":"C3"}`、
  `memo: null -> (无)`。
- 值按 JSON 文本展示：字符串带双引号；数字保留原文；对象与数组按键
  字节序排序后紧凑输出、无多余空格。整个对象/数组作为新增或删除值时，
  其中 `ignore` 的键省略，`secret` 的值写作 `"***"`。
- `secret` 子树内的差异改写为
  `路径：已变更（保密）`、`路径：已新增（保密）`、
  `路径：已删除（保密）`（全角冒号与括号），不泄露值与长度；
  路径取实际发生差异的位置。
- 排序按路径逐段比较：两段都是纯数字时按数值比较，否则按字节序；
  同一路径上 `removed` 先于 `added`。
- `Preview` 按同一路径次序每行一个叶子值：字符串叶子输出原文，数字保留
  原文，`null` 输出 `null`；空对象/空数组本身作为叶子输出 `{}`/`[]`；
  `ignore` 路径跳过；`secret` 路径输出 `***`。

## 验收

`acceptance/acceptance_test.go` 把题目“验收数据”的全部场景写成了精确断言
（Preview 十二行、执行版本一至五、容差边界与高精度、通配容差、
集合对象的 ignore/secret、重复元素最小下标配对、整棵 `items` 删除、
`refund`/`tags` 类型变化、策略错误、调用方变异独立性等）。

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./...
go test -race ./...
```

全部通过；标准库之外无任何依赖。
