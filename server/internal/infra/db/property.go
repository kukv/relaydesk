package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// propertyDefinitionRow はカスタムプロパティの定義 1 件。project_id が NULL なら共通の定義。名前は共通の定義どうし
// (ワークスペースの中)と、同じプロジェクトの専用の定義どうしで一意(それぞれ部分インデックス)。
type propertyDefinitionRow struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_property_definitions_shared_name,priority:1,where:project_id IS NULL"`
	ProjectID   *uuid.UUID `gorm:"type:uuid;uniqueIndex:idx_property_definitions_project_name,priority:1,where:project_id IS NOT NULL"`
	Name        string     `gorm:"type:text;not null;uniqueIndex:idx_property_definitions_shared_name,priority:2;uniqueIndex:idx_property_definitions_project_name,priority:2"`
	Type        string     `gorm:"type:text;not null"`
	Options     []byte     `gorm:"type:jsonb;not null"`
	Position    int        `gorm:"not null"`
	Archived    bool       `gorm:"not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (propertyDefinitionRow) TableName() string { return "property_definitions" }

// projectPropertySelectionRow はプロジェクトが選択した共通の定義 1 件。
type projectPropertySelectionRow struct {
	ProjectID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	PropertyID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt   time.Time
}

func (projectPropertySelectionRow) TableName() string { return "project_property_selections" }

// optionJSON は options 列(JSONB の配列)の要素。
type optionJSON struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Color    string    `json:"color"`
	Archived bool      `json:"archived"`
}

func optionsColumn(opts []property.Option) ([]byte, error) {
	out := make([]optionJSON, 0, len(opts))
	for _, o := range opts {
		out = append(out, optionJSON{ID: uuid.UUID(o.ID), Name: o.Name.String(), Color: o.Color.String(), Archived: o.Archived})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal options: %w", err)
	}
	return b, nil
}

func toPropertyRow(d property.Definition) (propertyDefinitionRow, error) {
	opts, err := optionsColumn(d.Options)
	if err != nil {
		return propertyDefinitionRow{}, err
	}
	row := propertyDefinitionRow{
		ID:          uuid.UUID(d.ID),
		WorkspaceID: uuid.UUID(d.WorkspaceID),
		Name:        d.Name.String(),
		Type:        string(d.Type),
		Options:     opts,
		Position:    d.Position,
		Archived:    d.Archived,
	}
	if d.ProjectOnly {
		pid := uuid.UUID(d.ProjectID)
		row.ProjectID = &pid
	}
	return row, nil
}

func (row propertyDefinitionRow) toDomain() (property.Definition, error) {
	corrupt := func(err error) (property.Definition, error) {
		return property.Definition{}, fmt.Errorf("corrupt property definition %s: %v", row.ID, err)
	}
	name, err := property.NewName(row.Name)
	if err != nil {
		return corrupt(err)
	}
	typ, err := property.ParseType(row.Type)
	if err != nil {
		return corrupt(err)
	}
	var raw []optionJSON
	if err := json.Unmarshal(row.Options, &raw); err != nil {
		return corrupt(err)
	}
	opts := make([]property.Option, 0, len(raw))
	for _, o := range raw {
		n, err := property.NewName(o.Name)
		if err != nil {
			return corrupt(err)
		}
		c, err := color.New(o.Color)
		if err != nil {
			return corrupt(err)
		}
		opts = append(opts, property.Option{ID: property.OptionID(o.ID), Name: n, Color: c, Archived: o.Archived})
	}
	d := property.Definition{
		ID:          property.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		Name:        name,
		Type:        typ,
		Options:     opts,
		Position:    row.Position,
		Archived:    row.Archived,
	}
	if row.ProjectID != nil {
		d.ProjectID, d.ProjectOnly = project.ID(*row.ProjectID), true
	}
	return d, nil
}

type PropertyRepository struct{ DB *gorm.DB }

func NewPropertyRepository(db *gorm.DB) *PropertyRepository {
	return &PropertyRepository{DB: db}
}

// sharedDefinitions はスコープのワークスペースの共通の定義に絞る。
func sharedDefinitions(q *gorm.DB, scope access.WorkspaceScope) *gorm.DB {
	return q.Where("workspace_id = ? AND project_id IS NULL", scope.WorkspaceID())
}

// projectDefinitions はスコープのプロジェクトの専用の定義に絞る。
func projectDefinitions(q *gorm.DB, ps access.ProjectScope) *gorm.DB {
	return q.Where("workspace_id = ? AND project_id = ?", ps.Workspace().WorkspaceID(), ps.ProjectID())
}

// Create は並び順を同じ範囲の末尾にして挿入する。同じ範囲の作成が同時に走ると並び順が重なることがあるが、一覧は
// (並び順, ID) で並べるので順は定まり、並べ替えで振り直せる。同名(と ID の重複)は ON CONFLICT DO NOTHING で判定する。
func (r *PropertyRepository) Create(ctx context.Context, d property.Definition) (property.Definition, error) {
	c := conn(ctx, r.DB)
	group := c.Model(&propertyDefinitionRow{}).Where("workspace_id = ?", uuid.UUID(d.WorkspaceID))
	if d.ProjectOnly {
		group = group.Where("project_id = ?", uuid.UUID(d.ProjectID))
	} else {
		group = group.Where("project_id IS NULL")
	}
	var next int
	if err := group.Select("COALESCE(MAX(position) + 1, 0)").Scan(&next).Error; err != nil {
		return property.Definition{}, fmt.Errorf("next property position: %w", err)
	}
	d.Position = next
	row, err := toPropertyRow(d)
	if err != nil {
		return property.Definition{}, err
	}
	res := c.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return property.Definition{}, fmt.Errorf("create property definition: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return property.Definition{}, fmt.Errorf("%w: property already exists", domain.ErrConflict)
	}
	return d, nil
}

func (r *PropertyRepository) FindSharedForUpdate(ctx context.Context, scope access.WorkspaceScope, id property.ID) (property.Definition, error) {
	return findDefinition(sharedDefinitions(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), scope), id)
}

func (r *PropertyRepository) FindProjectForUpdate(ctx context.Context, ps access.ProjectScope, id property.ID) (property.Definition, error) {
	return findDefinition(projectDefinitions(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps), id)
}

// findDefinition は q(範囲で絞り済み)から id の行を読む。無ければ ErrNotFound。
func findDefinition(q *gorm.DB, id property.ID) (property.Definition, error) {
	var row propertyDefinitionRow
	if err := q.Where("id = ?", uuid.UUID(id)).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return property.Definition{}, fmt.Errorf("%w: property", domain.ErrNotFound)
		}
		return property.Definition{}, fmt.Errorf("find property definition: %w", err)
	}
	return row.toDomain()
}

// Save は名前・選択肢・並び順・アーカイブを上書きする。型と共通・専用の別は変えない。
func (r *PropertyRepository) Save(ctx context.Context, scope access.WorkspaceScope, d property.Definition) error {
	opts, err := optionsColumn(d.Options)
	if err != nil {
		return err
	}
	res := conn(ctx, r.DB).Model(&propertyDefinitionRow{}).Where("id = ? AND workspace_id = ?", uuid.UUID(d.ID), scope.WorkspaceID()).
		Updates(map[string]any{"name": d.Name.String(), "options": opts, "position": d.Position, "archived": d.Archived, "updated_at": time.Now()})
	if res.Error != nil {
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: property name already used", domain.ErrConflict)
		}
		return fmt.Errorf("save property definition: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: property", domain.ErrNotFound)
	}
	return nil
}

func (r *PropertyRepository) ListShared(ctx context.Context, scope access.WorkspaceScope) ([]property.Definition, error) {
	var rows []propertyDefinitionRow
	if err := sharedDefinitions(conn(ctx, r.DB), scope).Order("position, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list property definitions: %w", err)
	}
	return toDefinitions(rows)
}

// ListSharedForUpdate は行を ID 昇順にロックしてから、並び順(同じなら ID 順)に並べて返す。
func (r *PropertyRepository) ListSharedForUpdate(ctx context.Context, scope access.WorkspaceScope) ([]property.Definition, error) {
	var rows []propertyDefinitionRow
	err := sharedDefinitions(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), scope).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lock property definitions: %w", err)
	}
	slices.SortStableFunc(rows, func(a, b propertyDefinitionRow) int { return a.Position - b.Position })
	return toDefinitions(rows)
}

// ListProjectForUpdate は行を ID 昇順にロックしてから、並び順(同じなら ID 順)に並べて返す。
func (r *PropertyRepository) ListProjectForUpdate(ctx context.Context, ps access.ProjectScope) ([]property.Definition, error) {
	var rows []propertyDefinitionRow
	err := projectDefinitions(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lock project property definitions: %w", err)
	}
	slices.SortStableFunc(rows, func(a, b propertyDefinitionRow) int { return a.Position - b.Position })
	return toDefinitions(rows)
}

func (r *PropertyRepository) ListForProject(ctx context.Context, ps access.ProjectScope) ([]appproperty.ProjectProperty, error) {
	shared, err := r.ListShared(ctx, ps.Workspace())
	if err != nil {
		return nil, err
	}
	selected, err := r.Selected(ctx, ps)
	if err != nil {
		return nil, err
	}
	var rows []propertyDefinitionRow
	if err := projectDefinitions(conn(ctx, r.DB), ps).Order("position, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list project property definitions: %w", err)
	}
	own, err := toDefinitions(rows)
	if err != nil {
		return nil, err
	}
	out := make([]appproperty.ProjectProperty, 0, len(shared)+len(own))
	for _, d := range shared {
		out = append(out, appproperty.ProjectProperty{Definition: d, Selected: slices.Contains(selected, d.ID)})
	}
	for _, d := range own {
		out = append(out, appproperty.ProjectProperty{Definition: d})
	}
	return out, nil
}

// FindSharedDefinitions は ids の共通の定義を ID 昇順に FOR SHARE で読む。1 つでも無い・専用・別のワークスペースの
// ものなら ErrValidation。重複した ID は 1 件として扱う。
func (r *PropertyRepository) FindSharedDefinitions(ctx context.Context, scope access.WorkspaceScope, ids []property.ID) ([]property.Definition, error) {
	uids := sortedPropertyIDs(ids)
	if len(uids) == 0 {
		return []property.Definition{}, nil
	}
	var rows []propertyDefinitionRow
	err := sharedDefinitions(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}), scope).
		Where("id IN ?", uids).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("find property definitions: %w", err)
	}
	if len(rows) != len(uids) {
		return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
	}
	return toDefinitions(rows)
}

// SaveSelection は ids に無い選択の行を消し、無い行を足す(集合を丸ごと消して入れ直さない)。
func (r *PropertyRepository) SaveSelection(ctx context.Context, ps access.ProjectScope, ids []property.ID) error {
	c := conn(ctx, r.DB)
	ws, pid := ps.Workspace().WorkspaceID(), ps.ProjectID()
	uids := sortedPropertyIDs(ids)
	del := c.Where("workspace_id = ? AND project_id = ?", ws, pid)
	if len(uids) > 0 {
		del = del.Where("property_id NOT IN ?", uids)
	}
	if err := del.Delete(&projectPropertySelectionRow{}).Error; err != nil {
		return fmt.Errorf("remove property selections: %w", err)
	}
	if len(uids) == 0 {
		return nil
	}
	rows := make([]projectPropertySelectionRow, 0, len(uids))
	for _, id := range uids {
		rows = append(rows, projectPropertySelectionRow{ProjectID: pid, PropertyID: id, WorkspaceID: ws})
	}
	if err := c.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
		return fmt.Errorf("add property selections: %w", err)
	}
	return nil
}

func (r *PropertyRepository) Selected(ctx context.Context, ps access.ProjectScope) ([]property.ID, error) {
	var uids []uuid.UUID
	err := conn(ctx, r.DB).Model(&projectPropertySelectionRow{}).
		Where("workspace_id = ? AND project_id = ?", ps.Workspace().WorkspaceID(), ps.ProjectID()).
		Order("property_id").Pluck("property_id", &uids).Error
	if err != nil {
		return nil, fmt.Errorf("list property selections: %w", err)
	}
	out := make([]property.ID, 0, len(uids))
	for _, u := range uids {
		out = append(out, property.ID(u))
	}
	return out, nil
}

// FindSharedMany はスコープのワークスペースの共通の定義と、そのプロジェクトの専用の定義から ids を ID 昇順に
// FOR SHARE で読み、そのプロジェクトで使えるか(UsableIn)を確かめる。重複した ID は 1 件として扱う。
func (r *PropertyRepository) FindSharedMany(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error) {
	defs, err := r.FindSharedManyForClone(ctx, ps, ids)
	if err != nil || len(defs) == 0 {
		return defs, err
	}
	selected, err := r.Selected(ctx, ps)
	if err != nil {
		return nil, err
	}
	for _, d := range defs {
		if !d.UsableIn(project.ID(ps.ProjectID()), slices.Contains(selected, d.ID)) {
			return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
	}
	return defs, nil
}

// FindSharedManyForClone は FindSharedMany と同じく ids を ID 昇順に FOR SHARE で読むが、そのプロジェクトで使えるかは
// 確かめない。複製で、元のタスクが保存済みの値を持つ定義(選択を外したものを含む)を押さえるためだけに使う。無い・
// 別のワークスペース・別のプロジェクトの専用の定義は ErrValidation(unknown property)。
func (r *PropertyRepository) FindSharedManyForClone(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error) {
	uids := sortedPropertyIDs(ids)
	if len(uids) == 0 {
		return []property.Definition{}, nil
	}
	var rows []propertyDefinitionRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("workspace_id = ? AND (project_id IS NULL OR project_id = ?) AND id IN ?", ps.Workspace().WorkspaceID(), ps.ProjectID(), uids).
		Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("find property definitions: %w", err)
	}
	if len(rows) != len(uids) {
		return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
	}
	return toDefinitions(rows)
}

// sortedPropertyIDs は ids を重複を除いて ID 昇順に並べる(複数の行を同じ順で押さえてデッドロックを避ける)。
func sortedPropertyIDs(ids []property.ID) []uuid.UUID {
	uids := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		uids = append(uids, uuid.UUID(id))
	}
	slices.SortFunc(uids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(uids)
}

func toDefinitions(rows []propertyDefinitionRow) ([]property.Definition, error) {
	out := make([]property.Definition, 0, len(rows))
	for _, row := range rows {
		d, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}
