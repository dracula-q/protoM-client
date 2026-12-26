//go:build linux && !android

package platform

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	sniObjectPath        = dbus.ObjectPath("/StatusNotifierItem")
	sniInterface         = "org.kde.StatusNotifierItem"
	sniWatcherName       = "org.kde.StatusNotifierWatcher"
	sniWatcherObjectPath = dbus.ObjectPath("/StatusNotifierWatcher")
	sniWatcherInterface  = "org.kde.StatusNotifierWatcher"
	dbusMenuObjectPath   = dbus.ObjectPath("/MenuBar")
	dbusMenuInterface    = "com.canonical.dbusmenu"
)

var linuxTrayCounter atomic.Uint64

type sniPixmap struct {
	Width  int32
	Height int32
	Pixels []byte
}

type sniToolTip struct {
	IconName    string
	IconPixmap  []sniPixmap
	Title       string
	Description string
}

type dbusMenuItem struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type dbusMenuGroupProp struct {
	ID    int32
	Props map[string]dbus.Variant
}

type dbusMenuEvent struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}

type linuxTrayBackend struct {
	conn    *dbus.Conn
	busName string
	cfg     TrayConfig

	sniProps  *prop.Properties
	menuProps *prop.Properties
	sni       *sniItemServer
	menu      *dbusMenuServer

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

func newPlatformTray(cfg TrayConfig) (platformTrayBackend, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("platform: connect session D-Bus for tray: %w", err)
	}

	busName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-%d", os.Getpid(), linuxTrayCounter.Add(1))
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: request D-Bus name %s: %w", busName, err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: D-Bus name %s already owned", busName)
	}

	state := cfg.InitialState.Normalize()
	sni := &sniItemServer{cfg: cfg}
	menu := newDBusMenuServer(cfg, state)

	if err := conn.Export(sni, sniObjectPath, sniInterface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export StatusNotifierItem: %w", err)
	}
	sniProps, err := prop.Export(conn, sniObjectPath, buildSNIPropSpec(cfg, state))
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export StatusNotifierItem properties: %w", err)
	}
	sniIntro := &introspect.Node{
		Name: string(sniObjectPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       sniInterface,
				Methods:    introspect.Methods(sni),
				Properties: sniProps.Introspection(sniInterface),
				Signals: []introspect.Signal{
					{Name: "NewTitle"},
					{Name: "NewIcon"},
					{Name: "NewAttentionIcon"},
					{Name: "NewOverlayIcon"},
					{Name: "NewToolTip"},
					{Name: "NewStatus", Args: []introspect.Arg{{Name: "status", Type: "s"}}},
				},
			},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(sniIntro), sniObjectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export StatusNotifierItem introspectable: %w", err)
	}

	if err := conn.Export(menu, dbusMenuObjectPath, dbusMenuInterface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export DBusMenu: %w", err)
	}
	menuProps, err := prop.Export(conn, dbusMenuObjectPath, buildDBusMenuPropSpec())
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export DBusMenu properties: %w", err)
	}
	menuIntro := &introspect.Node{
		Name: string(dbusMenuObjectPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       dbusMenuInterface,
				Methods:    introspect.Methods(menu),
				Properties: menuProps.Introspection(dbusMenuInterface),
				Signals: []introspect.Signal{
					{
						Name: "LayoutUpdated",
						Args: []introspect.Arg{
							{Name: "revision", Type: "u"},
							{Name: "parent", Type: "i"},
						},
					},
					{
						Name: "ItemsPropertiesUpdated",
						Args: []introspect.Arg{
							{Name: "updatedProps", Type: "a(ia{sv})"},
							{Name: "removedProps", Type: "a(ias)"},
						},
					},
				},
			},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(menuIntro), dbusMenuObjectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("platform: export DBusMenu introspectable: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	b := &linuxTrayBackend{
		conn:      conn,
		busName:   busName,
		cfg:       cfg,
		sniProps:  sniProps,
		menuProps: menuProps,
		sni:       sni,
		menu:      menu,
		ctx:       ctx,
		cancel:    cancel,
	}

	// Best-effort initial registration with StatusNotifierWatcher; also watch
	// NameOwnerChanged so panel/Waybar restarts re-register automatically.
	b.registerWithWatcher()
	b.wg.Add(1)
	go b.watchStatusNotifierWatcher()

	return b, nil
}

func (b *linuxTrayBackend) registerWithWatcher() {
	obj := b.conn.Object(sniWatcherName, sniWatcherObjectPath)
	_ = obj.Call(sniWatcherInterface+".RegisterStatusNotifierItem", 0, b.busName).Err
}

func (b *linuxTrayBackend) watchStatusNotifierWatcher() {
	defer b.wg.Done()
	if err := b.conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, sniWatcherName),
	); err != nil {
		return
	}
	sigCh := make(chan *dbus.Signal, 4)
	b.conn.Signal(sigCh)
	defer b.conn.RemoveSignal(sigCh)

	for {
		select {
		case <-b.ctx.Done():
			return
		case sig, ok := <-sigCh:
			if !ok {
				return
			}
			// NameOwnerChanged(name, oldOwner, newOwner): when newOwner != "", watcher came online.
			if len(sig.Body) >= 3 {
				if newOwner, ok := sig.Body[2].(string); ok && newOwner != "" {
					b.registerWithWatcher()
				}
			}
		}
	}
}

func (b *linuxTrayBackend) update(state TrayState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	rev := b.menu.updateState(state)
	// IconPixmap and ToolTip use EmitFalse so SetMust cannot panic if D-Bus
	// disconnects; we emit the SNI change signals below and ignore errors.
	b.sniProps.SetMust(sniInterface, "IconPixmap", makeSNIPixmaps(state.Status))
	b.sniProps.SetMust(sniInterface, "ToolTip", makeSNIToolTip(b.cfg.Title, state))
	_ = b.conn.Emit(sniObjectPath, sniInterface+".NewIcon")
	_ = b.conn.Emit(sniObjectPath, sniInterface+".NewToolTip")
	_ = b.conn.Emit(sniObjectPath, sniInterface+".NewStatus", "Active")
	_ = b.conn.Emit(dbusMenuObjectPath, dbusMenuInterface+".LayoutUpdated", rev, int32(0))
}

func (b *linuxTrayBackend) close() error {
	b.closeOnce.Do(func() {
		b.cancel()
		b.wg.Wait()
		b.mu.Lock()
		b.closed = true
		defer b.mu.Unlock()
		_ = b.conn.Export(nil, sniObjectPath, sniInterface)
		_ = b.conn.Export(nil, sniObjectPath, "org.freedesktop.DBus.Properties")
		_ = b.conn.Export(nil, sniObjectPath, "org.freedesktop.DBus.Introspectable")
		_ = b.conn.Export(nil, dbusMenuObjectPath, dbusMenuInterface)
		_ = b.conn.Export(nil, dbusMenuObjectPath, "org.freedesktop.DBus.Properties")
		_ = b.conn.Export(nil, dbusMenuObjectPath, "org.freedesktop.DBus.Introspectable")
		_, _ = b.conn.ReleaseName(b.busName)
		b.closeErr = b.conn.Close()
	})
	return b.closeErr
}

func makeSNIPixmaps(status TrayStatus) []sniPixmap {
	w24, h24, p24 := RenderTrayIconARGB32(status, 24)
	w32, h32, p32 := RenderTrayIconARGB32(status, 32)
	return []sniPixmap{
		{Width: int32(w24), Height: int32(h24), Pixels: p24},
		{Width: int32(w32), Height: int32(h32), Pixels: p32},
	}
}

func makeSNIToolTip(title string, state TrayState) sniToolTip {
	return sniToolTip{
		IconName:    "",
		IconPixmap:  []sniPixmap{},
		Title:       title,
		Description: state.StatusLine(),
	}
}

func buildSNIPropSpec(cfg TrayConfig, state TrayState) map[string]map[string]*prop.Prop {
	return map[string]map[string]*prop.Prop{
		sniInterface: {
			"Category":            {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":                  {Value: cfg.AppID, Writable: false, Emit: prop.EmitTrue},
			"Title":               {Value: cfg.Title, Writable: false, Emit: prop.EmitTrue},
			"Status":              {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"WindowId":            {Value: int32(0), Writable: false, Emit: prop.EmitTrue},
			"IconName":            {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap":          {Value: makeSNIPixmaps(state.Status), Writable: false, Emit: prop.EmitFalse},
			"OverlayIconName":     {Value: "", Writable: false, Emit: prop.EmitTrue},
			"OverlayIconPixmap":   {Value: []sniPixmap{}, Writable: false, Emit: prop.EmitTrue},
			"AttentionIconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"AttentionIconPixmap": {Value: []sniPixmap{}, Writable: false, Emit: prop.EmitTrue},
			"AttentionMovieName":  {Value: "", Writable: false, Emit: prop.EmitTrue},
			"ToolTip":             {Value: makeSNIToolTip(cfg.Title, state), Writable: false, Emit: prop.EmitFalse},
			"ItemIsMenu":          {Value: false, Writable: false, Emit: prop.EmitTrue},
			"Menu":                {Value: dbusMenuObjectPath, Writable: false, Emit: prop.EmitTrue},
		},
	}
}

func buildDBusMenuPropSpec() map[string]map[string]*prop.Prop {
	return map[string]map[string]*prop.Prop{
		dbusMenuInterface: {
			"Version":       {Value: uint32(3), Writable: false, Emit: prop.EmitTrue},
			"TextDirection": {Value: "ltr", Writable: false, Emit: prop.EmitTrue},
			"Status":        {Value: "normal", Writable: false, Emit: prop.EmitTrue},
			"IconThemePath": {Value: []string{}, Writable: false, Emit: prop.EmitTrue},
		},
	}
}

type sniItemServer struct {
	cfg TrayConfig
}

func (s *sniItemServer) Activate(x, y int32) *dbus.Error {
	dispatchTrayMenuAction(s.cfg, trayMenuShow)
	return nil
}

func (s *sniItemServer) SecondaryActivate(x, y int32) *dbus.Error {
	dispatchTrayMenuAction(s.cfg, trayMenuToggleConnect)
	return nil
}

func (s *sniItemServer) ContextMenu(x, y int32) *dbus.Error {
	return nil
}

func (s *sniItemServer) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

type dbusMenuServer struct {
	cfg TrayConfig

	mu       sync.RWMutex
	revision uint32
	root     TrayMenuNode
}

func newDBusMenuServer(cfg TrayConfig, initial TrayState) *dbusMenuServer {
	return &dbusMenuServer{
		cfg:      cfg,
		revision: 1,
		root:     BuildTrayMenu(initial),
	}
}

func (m *dbusMenuServer) updateState(state TrayState) uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revision++
	m.root = BuildTrayMenu(state)
	return m.revision
}

func (m *dbusMenuServer) GetLayout(parentID int32, recursionDepth int32, propertyNames []string) (uint32, dbusMenuItem, *dbus.Error) {
	m.mu.RLock()
	rev := m.revision
	root := m.root
	m.mu.RUnlock()

	node, ok := findMenuNode(root, parentID)
	if !ok {
		return rev, dbusMenuItem{ID: parentID, Props: map[string]dbus.Variant{}, Children: []dbus.Variant{}}, nil
	}
	return rev, convertMenuNodeToDBus(node, recursionDepth, propertyNames), nil
}

func (m *dbusMenuServer) GetGroupProperties(ids []int32, propertyNames []string) ([]dbusMenuGroupProp, *dbus.Error) {
	m.mu.RLock()
	root := m.root
	m.mu.RUnlock()

	out := make([]dbusMenuGroupProp, 0, len(ids))
	for _, id := range ids {
		if node, ok := findMenuNode(root, id); ok {
			out = append(out, dbusMenuGroupProp{
				ID:    node.ID,
				Props: menuNodeProps(node, propertyNames),
			})
		}
	}
	return out, nil
}

func (m *dbusMenuServer) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	m.mu.RLock()
	root := m.root
	m.mu.RUnlock()

	node, ok := findMenuNode(root, id)
	if !ok {
		return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("menu item %d not found", id))
	}
	props := menuNodeProps(node, []string{name})
	v, exists := props[name]
	if !exists {
		return dbus.MakeVariant(""), nil
	}
	return v, nil
}

func (m *dbusMenuServer) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if eventID == "clicked" {
		dispatchTrayMenuAction(m.cfg, id)
	}
	return nil
}

func (m *dbusMenuServer) EventGroup(events []dbusMenuEvent) ([]int32, *dbus.Error) {
	for _, ev := range events {
		if ev.EventID == "clicked" {
			dispatchTrayMenuAction(m.cfg, ev.ID)
		}
	}
	return []int32{}, nil
}

func (m *dbusMenuServer) AboutToShow(id int32) (bool, *dbus.Error) {
	return false, nil
}

func (m *dbusMenuServer) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}

func findMenuNode(n TrayMenuNode, id int32) (TrayMenuNode, bool) {
	if n.ID == id {
		return n, true
	}
	for _, ch := range n.Children {
		if found, ok := findMenuNode(ch, id); ok {
			return found, true
		}
	}
	return TrayMenuNode{}, false
}

func convertMenuNodeToDBus(n TrayMenuNode, depth int32, propNames []string) dbusMenuItem {
	item := dbusMenuItem{
		ID:       n.ID,
		Props:    menuNodeProps(n, propNames),
		Children: make([]dbus.Variant, 0),
	}
	if depth == 0 || len(n.Children) == 0 {
		return item
	}
	nextDepth := depth
	if nextDepth > 0 {
		nextDepth--
	}
	for _, ch := range n.Children {
		item.Children = append(item.Children, dbus.MakeVariant(convertMenuNodeToDBus(ch, nextDepth, propNames)))
	}
	return item
}

func menuNodeProps(n TrayMenuNode, filter []string) map[string]dbus.Variant {
	all := make(map[string]dbus.Variant, 6)
	if n.ID == trayMenuRoot {
		all["children-display"] = dbus.MakeVariant("submenu")
	} else if n.Separator {
		all["type"] = dbus.MakeVariant("separator")
		all["visible"] = dbus.MakeVariant(true)
	} else {
		all["label"] = dbus.MakeVariant(n.Label)
		all["enabled"] = dbus.MakeVariant(n.Enabled)
		all["visible"] = dbus.MakeVariant(true)
		if len(n.Children) > 0 {
			all["children-display"] = dbus.MakeVariant("submenu")
		}
		if n.ToggleType != "" {
			all["toggle-type"] = dbus.MakeVariant(n.ToggleType)
			state := int32(0)
			if n.Checked {
				state = 1
			}
			all["toggle-state"] = dbus.MakeVariant(state)
		}
	}
	if len(filter) == 0 {
		return all
	}
	out := make(map[string]dbus.Variant, len(filter))
	for _, name := range filter {
		if v, ok := all[name]; ok {
			out[name] = v
		}
	}
	return out
}
