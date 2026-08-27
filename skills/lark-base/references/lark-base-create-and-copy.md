# Base 创建与资源复制

本页统一处理新建 Base、复制整个 Base 与复制单个 Table。先完成目标实体解析，再按下表选择命令。

## 选择资源层级

| 目标对象 | 命令 | 结果位置 |
|---|---|---|
| 从零创建独立 Base | `+base-create` | 新 Base |
| 把现有 Base 或 Base 模板复制为独立副本 | `+base-copy` | 新 Base |
| 在现有 Base 中复制单个 Table | `+table-copy` | 当前 Base 的 Block 树 |

## 写入前确认

创建或复制前先确定会实质影响请求结果的输入。缺失信息无法从用户请求唯一推导时，一次性询问并等待确认。CLI 的可选参数和平台默认值只描述传输行为，不代表用户已授权补齐业务语义。

- 创建 Base：名称无法从请求推导时先询问。请求要求可用的业务结构、但没有足够信息构造首表 schema 时，先确认结构；明确要求空白或平台默认 Base 时可直接使用默认首表。自定义首表 fields 时读取 [Field Schema](lark-base-field-schema.md)。
- 复制 Base：确认需要内容副本还是仅结构。`+base-copy` 默认复制内容；只有用户明确要求仅保留结构时使用 `--without-content`。
- 复制 Table：确认需要 schema 还是 schema 与 records。`+table-copy` 默认只复制 schema；需要 records 时使用 `--range all`，需要等待异步复制完成时使用 `--wait` 或按返回的 `next_command` 查询状态。

`+base-copy` 创建独立 Base，不向源 Base 新增 Table；仍受源资源的复制权限约束。`+table-copy` 会在 `--base-token` 指定的当前 Base 内写入新 Table，需要该 Base 的写权限。权限失败不改变操作层级或复制范围，身份和授权恢复继续遵循顶层规则。

## 完成与回报

写入成功响应先证明操作已被接受或完成；任务需要确认最终状态时，再使用新对象自己的坐标读回。复制后的资源 ID 和系统管理元数据可能重新生成，不能复用源对象 ID，也不能仅凭内部标识变化判断用户数据丢失。

最终答复显式回报：

- 新对象名称；
- 响应实际返回的新 Base token（`base_token` 或 `app_token`）；Table 完成复制后回报 `table_id`；
- 返回中提供的访问 URL；
- 创建方式或复制范围；
- 操作状态；异步复制还需回报 `state` / `completed`，未完成时回报 `task_id` 和 `next_command`，不宣称已经复制完成；
- 实际核验过的结构、记录或字段范围；
- bot 身份返回的 `permission_grant`（如有）。

只验证表数、记录数或抽样内容时，按实际范围描述核验结果；只有完整比较用户要求的目标资源和业务数据后，才能声称该范围内容一致。系统生成的资源 ID、审计字段和内部 token 变化单独说明，不把它们直接判定为业务内容丢失。
