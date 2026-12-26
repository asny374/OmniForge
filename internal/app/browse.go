package app

import (
	"context"
	"errors"
	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
	"path/filepath"
	"strings"
)

func (s *Service) BrowsePartition(source, dir, leaf string, page int) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "browse", apperr.New(apperr.CodeInvalidPath, "请先选择要只读浏览的分区镜像文件。", ""))
	}
	id, err := s.queue.Submit("partition_browse", "只读浏览 · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(5, "正在按需读取镜像目录")
		result, err := imgengine.Browse(ctx, source, dir, leaf, page)
		if err != nil {
			var known *apperr.Error
			if errors.As(err, &known) || ctx.Err() != nil {
				return nil, err
			}
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取镜像目录或文件，请检查镜像格式和完整性。", source, err)
		}
		return result, nil
	})
	if err != nil {
		return errResp[string](s.logger, "browse", err)
	}
	return okResp(id)
}
