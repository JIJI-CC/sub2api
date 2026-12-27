package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type jijiUpdateChecker interface {
	CheckUpdate(ctx context.Context, force bool) (*service.UpdateInfo, error)
}

// JijiUpdateDisabled 包装 SystemHandler 的更新服务：保留上游新版本检查与更新提醒，
// 但固定上报 build_type=source（前端仅展示新版本提醒与 Release 链接，不展示一键更新/回滚入口），
// 并在服务端拒绝所有在线更新与回滚操作。
type JijiUpdateDisabled struct {
	updateSvc jijiUpdateChecker
}

func NewJijiUpdateDisabled(updateSvc *service.UpdateService) *JijiUpdateDisabled {
	if updateSvc == nil {
		return &JijiUpdateDisabled{}
	}
	return &JijiUpdateDisabled{updateSvc: updateSvc}
}

func (d *JijiUpdateDisabled) CheckUpdate(ctx context.Context, force bool) (*service.UpdateInfo, error) {
	if d == nil || d.updateSvc == nil {
		return &service.UpdateInfo{BuildType: "source"}, nil
	}
	info, err := d.updateSvc.CheckUpdate(ctx, force)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return &service.UpdateInfo{BuildType: "source"}, nil
	}
	copied := *info
	copied.BuildType = "source"
	return &copied, nil
}

func (d *JijiUpdateDisabled) PerformUpdate(context.Context) error {
	return service.ErrOnlineUpdateDisabled
}

func (d *JijiUpdateDisabled) Rollback() error {
	return service.ErrOnlineUpdateDisabled
}

func (d *JijiUpdateDisabled) ListRollbackVersions(context.Context) ([]service.RollbackVersion, error) {
	return nil, service.ErrOnlineUpdateDisabled
}

func (d *JijiUpdateDisabled) RollbackToVersion(context.Context, string) error {
	return service.ErrOnlineUpdateDisabled
}
