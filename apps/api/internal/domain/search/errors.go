package domainsearch

import "errors"

var (
	ErrRecall       = errors.New("检索服务暂不可用，请稍后重试")
	ErrMode         = errors.New("检索模式须为 keyword、semantic 或 hybrid")
	ErrInvalidQuery = errors.New("请输入 2 至 64 个字符，最多 8 个关键词，每词至少 2 个字符")
	ErrInvalidLimit = errors.New("每页数量须在 1 至 50 之间")
	ErrCursor       = errors.New("搜索游标无效，请重新搜索")
	ErrExpired      = errors.New("搜索快照已过期，请重新搜索")
	ErrUnavailable  = errors.New("搜索分页暂不可用，请重新搜索")
)
