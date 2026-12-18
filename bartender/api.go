package bartender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/viam-labs/cocktail-bot/bartender/order"
	toggleswitch "go.viam.com/rdk/components/switch"
)

func (b *bartender) DoCommand(ctx context.Context, cmd map[string]any) (map[string]any, error) {
	if _, ok := cmd["get_queue"]; ok {
		return b.handleGetQueue()
	}
	if _, ok := cmd["start_next"]; ok {
		return map[string]any{"released": b.queue.Release()}, nil
	}
	if raw, ok := cmd["cancel_order"]; ok {
		return b.handleCancelOrder(raw)
	}
	if _, ok := cmd["cancel"]; ok {
		return b.handleCancel()
	}
	if _, ok := cmd["get_status"]; ok {
		return b.handleGetStatus()
	}
	if raw, ok := cmd["execute_action"]; ok {
		return b.handleExecuteAction(ctx, raw)
	}
	if raw, ok := cmd["pickup_pour_return"]; ok {
		return b.handlePickupPourReturn(ctx, raw)
	}
	if raw, ok := cmd["grab_bottle"]; ok {
		return b.handleGrabBottle(ctx, raw)
	}
	if raw, ok := cmd["grab_shaker"]; ok {
		return b.handleGrabShaker(ctx, raw)
	}
	if raw, ok := cmd["dispense_ice"]; ok {
		return b.handleDispenseIce(ctx, raw)
	}
	if raw, ok := cmd["pour_into_glasses"]; ok {
		return b.handlePourIntoGlasses(ctx, raw)
	}
	if _, ok := cmd["find_glass"]; ok {
		return b.handleFindGlass(ctx)
	}
	if raw, ok := cmd["find_and_pour"]; ok {
		return b.handleFindAndPour(ctx, raw)
	}
	if raw, ok := cmd["mix"]; ok {
		return b.handleMix(ctx, raw)
	}
	if raw, ok := cmd["stir"]; ok {
		return b.handleStir(ctx, raw)
	}
	if raw, ok := cmd["find_and_pour_from_shaker"]; ok {
		return b.handleFindAndPourFromShaker(ctx, raw)
	}
	if raw, ok := cmd["pour_from_shaker"]; ok {
		return b.handlePourFromShaker(ctx, raw)
	}
	if raw, ok := cmd["clean_shaker"]; ok {
		return b.handleCleanShaker(ctx, raw)
	}
	if _, ok := cmd["open_fridge_door"]; ok {
		return b.handleFridgeDoor(ctx, b.openFridgeDoor)
	}
	if _, ok := cmd["close_fridge_door"]; ok {
		return b.handleFridgeDoor(ctx, b.closeFridgeDoor)
	}
	if raw, ok := cmd["pour_into_shaker"]; ok {
		return b.handlePourIntoShaker(ctx, raw)
	}
	if raw, ok := cmd["two_arm_shake"]; ok {
		return b.handleTwoArmShake(ctx, raw)
	}
	if _, ok := cmd["attach_arm2_strainer"]; ok {
		return b.handleAttachArm2Strainer(ctx)
	}
	if _, ok := cmd["detach_arm2_strainer"]; ok {
		return b.handleDetachArm2Strainer()
	}
	if raw, ok := cmd["attach_strainer"]; ok {
		return b.handleStrainer(ctx, "attach_strainer", raw, b.attachStrainer)
	}
	if raw, ok := cmd["return_strainer"]; ok {
		return b.handleStrainer(ctx, "return_strainer", raw, b.returnStrainer)
	}
	if _, ok := cmd["get_recipes"]; ok {
		return b.handleGetRecipes()
	}
	if _, ok := cmd["get_glasses"]; ok {
		return b.handleGetGlasses()
	}
	if _, ok := cmd["get_pour_menus"]; ok {
		return b.handleGetPourMenus()
	}
	if _, ok := cmd["get_inventory"]; ok {
		return b.handleGetInventory()
	}
	if _, ok := cmd["get_bottles"]; ok {
		return b.handleGetBottles()
	}
	if raw, ok := cmd["update_inventory_item"]; ok {
		return b.handleUpdateInventoryItem(raw)
	}
	if raw, ok := cmd["delete_inventory_item"]; ok {
		return b.handleDeleteInventoryItem(raw)
	}
	if raw, ok := cmd["update_recipes"]; ok {
		return b.handleUpdateRecipes(raw)
	}
	if raw, ok := cmd["update_pour_menus"]; ok {
		return b.handleUpdatePourMenus(raw)
	}
	if raw, ok := cmd["update_slot_assignment"]; ok {
		return b.handleUpdateSlotAssignment(raw)
	}
	if raw, ok := cmd["clear_slot_assignment"]; ok {
		return b.handleClearSlotAssignment(raw)
	}
	if raw, ok := cmd["update_pourer_oz"]; ok {
		return b.handleUpdatePourerOz(raw)
	}
	if raw, ok := cmd["update_category"]; ok {
		return b.handleUpdateCategory(raw)
	}
	if raw, ok := cmd["update_whiskey_profile"]; ok {
		return b.handleUpdateWhiskeyProfile(raw)
	}
	if raw, ok := cmd["clear_whiskey_profile"]; ok {
		return b.handleClearWhiskeyProfile(raw)
	}
	if raw, ok := cmd["make_cocktail"]; ok {
		return b.handleMakeCocktail(ctx, raw)
	}
	if raw, ok := cmd["stock_bottle"]; ok {
		return b.handleStockBottle(ctx, raw)
	}
	if raw, ok := cmd["retrieve_bottle"]; ok {
		return b.handleRetrieveBottle(ctx, raw)
	}
	if raw, ok := cmd["move_bottle"]; ok {
		return b.handleMoveBottle(ctx, raw)
	}
	return nil, fmt.Errorf("unknown command, supported: get_queue, start_next, cancel_order, get_status, cancel, execute_action, pickup_pour_return, grab_bottle, grab_shaker, dispense_ice, pour_into_glasses, find_glass, find_and_pour, find_and_pour_from_shaker, mix, stir, pour_from_shaker, clean_shaker, open_fridge_door, close_fridge_door, pour_into_shaker, two_arm_shake, attach_strainer, return_strainer, get_recipes, get_glasses, get_pour_menus, get_inventory, get_bottles, update_inventory_item, delete_inventory_item, update_recipes, update_pour_menus, update_slot_assignment, clear_slot_assignment, update_pourer_oz, update_category, update_whiskey_profile, clear_whiskey_profile, make_cocktail, stock_bottle, retrieve_bottle, move_bottle")
}

func (b *bartender) handleGetQueue() (map[string]any, error) {
	// Round-trip through JSON so DoCommand sees plain maps with the json tag names and RFC 3339 times.
	raw, err := json.Marshal(b.queue.State())
	if err != nil {
		return nil, fmt.Errorf("get_queue: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("get_queue: %w", err)
	}
	return resp, nil
}

func (b *bartender) handleCancelOrder(raw any) (map[string]any, error) {
	m, _ := raw.(map[string]any)
	id, _ := m["order_id"].(string)
	if id == "" {
		return nil, errors.New("cancel_order: 'order_id' is required")
	}
	removed, err := b.queue.Remove(id)
	if err != nil {
		return nil, fmt.Errorf("cancel_order: %w", err)
	}
	return map[string]any{"removed": removed}, nil
}

func (b *bartender) handleCancel() (map[string]any, error) {
	cancelled := b.cancelRunning()
	b.detachHeld()
	b.detachParked()
	// Stopping a swing leaves the door partway; only a Cancel once nothing runs means it was shut by hand.
	if !cancelled {
		b.markFridgeDoorShut()
	}
	return map[string]any{"cancelled": cancelled}, nil
}

func (b *bartender) handleGetStatus() (map[string]any, error) {
	snap := b.status.snapshot()
	resp := map[string]any{
		"is_busy":      snap.busy,
		"count":        float64(b.queue.State().Count),
		"current_step": "",
	}
	if snap.busy {
		resp["drink"] = snap.drink
		resp["started_at"] = snap.started.UTC().Format(time.RFC3339)
		resp["elapsed_ms"] = time.Since(snap.started).Milliseconds()
		if len(snap.history) > 0 {
			resp["current_step"] = snap.history[len(snap.history)-1].Step
		}
	}
	history := make([]any, len(snap.history))
	for i, e := range snap.history {
		history[i] = map[string]any{
			"step":       e.Step,
			"started_at": e.StartedAt.UTC().Format(time.RFC3339),
		}
	}
	resp["step_history"] = history
	if b.cfg.Fridge != nil {
		resp["fridge_door_open_degs"] = b.fridgeDoorOpenDegs()
	}
	if snap.lastOutcome != nil {
		out := map[string]any{
			"drink":    snap.lastOutcome.Drink,
			"ended_at": snap.lastOutcome.EndedAt.UTC().Format(time.RFC3339),
		}
		if snap.lastOutcome.Err != nil {
			out["error"] = snap.lastOutcome.Err.Error()
		}
		resp["last_outcome"] = out
	}
	return resp, nil
}

func (b *bartender) handleExecuteAction(ctx context.Context, raw any) (map[string]any, error) {
	pose, err := parseExecuteAction(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	duration, err := b.moveArmToPose(ctx, pose)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pose":        pose,
		"duration_ms": duration.Milliseconds(),
	}, nil
}

func (b *bartender) handlePickupPourReturn(ctx context.Context, raw any) (map[string]any, error) {
	bottle, pourMs, err := parsePickupPourReturn(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.pickupPourReturn(ctx, bottle, pourMs); err != nil {
		return nil, err
	}
	return map[string]any{
		"bottle":      bottle,
		"pour_ms":     pourMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func (b *bartender) handleGrabBottle(ctx context.Context, raw any) (map[string]any, error) {
	bottle, err := parseGrabBottle(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	bottleSw, err := b.findSwitch(bottle)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	if _, err := b.pickupBottle(ctx, bottleSw); err != nil {
		return nil, err
	}
	return map[string]any{
		"bottle":      bottle,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseGrabBottle(raw any) (string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("grab_bottle: expected object with 'bottle', got %T", raw)
	}
	bottle, _ := m["bottle"].(string)
	if bottle == "" {
		return "", fmt.Errorf("grab_bottle: 'bottle' is required")
	}
	return bottle, nil
}

func (b *bartender) handleGrabShaker(ctx context.Context, raw any) (map[string]any, error) {
	switchName, source, err := parseGrabShaker(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	sw, err := b.findSwitch(switchName)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	if err := b.pickupShaker(ctx, sw, source); err != nil {
		return nil, err
	}
	return map[string]any{
		"source":      source,
		"switch":      switchName,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseGrabShaker(raw any) (string, string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", "", fmt.Errorf("grab_shaker: expected object with 'switch' and 'source', got %T", raw)
	}
	switchName, _ := m["switch"].(string)
	if switchName == "" {
		return "", "", fmt.Errorf("grab_shaker: 'switch' is required (name of the pose switcher holding the shaker poses)")
	}
	source, _ := m["source"].(string)
	switch source {
	case "shaker-home":
		return switchName, source, nil
	case "":
		return "", "", fmt.Errorf("grab_shaker: 'source' is required (shaker-home)")
	default:
		return "", "", fmt.Errorf("grab_shaker: 'source' must be shaker-home, got %q", source)
	}
}

func (b *bartender) handlePourIntoGlasses(ctx context.Context, raw any) (map[string]any, error) {
	req, err := parsePourIntoGlasses(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.pourIntoGlasses(ctx, req); err != nil {
		return nil, err
	}
	return map[string]any{
		"bottle":      req.bottle,
		"pour_ms":     req.pourMs,
		"glasses":     len(req.glasses),
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func foundGlassResponse(g foundGlass) map[string]any {
	return map[string]any{
		"x":        g.center.X,
		"y":        g.center.Y,
		"z":        g.center.Z,
		"label":    g.label,
		"lower_mm": g.lowerMM,
		"pan_deg":  g.panDeg,
	}
}

func (b *bartender) handleFindGlass(ctx context.Context) (map[string]any, error) {
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	glasses, err := b.findGlasses(ctx)
	if err != nil {
		return nil, err
	}
	all := make([]any, len(glasses))
	for i, g := range glasses {
		all[i] = foundGlassResponse(g)
	}
	return map[string]any{"glass": foundGlassResponse(glasses[0]), "glasses": all}, nil
}

func (b *bartender) handleFindAndPour(ctx context.Context, raw any) (map[string]any, error) {
	bottle, pourMs, err := parsePickupPourReturn(raw)
	if err != nil {
		return nil, fmt.Errorf("find_and_pour: %w", err)
	}
	mouthOffsetMM, err := parseMouthOffset(raw.(map[string]any))
	if err != nil {
		return nil, fmt.Errorf("find_and_pour: %w", err)
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	glass, err := b.findAndPour(ctx, bottle, pourMs, mouthOffsetMM)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"glass":       foundGlassResponse(glass),
		"bottle":      bottle,
		"pour_ms":     pourMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parsePickupPourReturn(raw any) (string, int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("pickup_pour_return: expected object with 'bottle' and 'pour_ms', got %T", raw)
	}
	bottle, _ := m["bottle"].(string)
	if bottle == "" {
		return "", 0, fmt.Errorf("pickup_pour_return: 'bottle' is required")
	}
	var pourMs int
	switch v := m["pour_ms"].(type) {
	case float64:
		pourMs = int(v)
	case int:
		pourMs = v
	default:
		return "", 0, fmt.Errorf("pickup_pour_return: 'pour_ms' must be a number")
	}
	if pourMs < 0 {
		return "", 0, fmt.Errorf("pickup_pour_return: 'pour_ms' must be >= 0")
	}
	return bottle, pourMs, nil
}

func (b *bartender) handleDispenseIce(ctx context.Context, raw any) (map[string]any, error) {
	station, dwellMs, err := parseDispenseIce(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.dispenseIce(ctx, station, dwellMs); err != nil {
		return nil, err
	}
	return map[string]any{
		"station":     station,
		"dwell_ms":    dwellMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseDispenseIce(raw any) (string, int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("dispense_ice: expected object with 'station' and 'dwell_ms', got %T", raw)
	}
	station, _ := m["station"].(string)
	if station == "" {
		return "", 0, fmt.Errorf("dispense_ice: 'station' is required")
	}
	var dwellMs int
	switch v := m["dwell_ms"].(type) {
	case float64:
		dwellMs = int(v)
	case int:
		dwellMs = v
	default:
		return "", 0, fmt.Errorf("dispense_ice: 'dwell_ms' must be a number")
	}
	if dwellMs < 0 {
		return "", 0, fmt.Errorf("dispense_ice: 'dwell_ms' must be >= 0")
	}
	return station, dwellMs, nil
}

func (b *bartender) handleMix(ctx context.Context, raw any) (map[string]any, error) {
	station, dwellMs, err := parseMix(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.mix(ctx, station, dwellMs); err != nil {
		return nil, err
	}
	return map[string]any{
		"station":     station,
		"dwell_ms":    dwellMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseMix(raw any) (string, int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("mix: expected object with 'station' and 'dwell_ms', got %T", raw)
	}
	station, _ := m["station"].(string)
	if station == "" {
		return "", 0, fmt.Errorf("mix: 'station' is required")
	}
	var dwellMs int
	switch v := m["dwell_ms"].(type) {
	case float64:
		dwellMs = int(v)
	case int:
		dwellMs = v
	default:
		return "", 0, fmt.Errorf("mix: 'dwell_ms' must be a number")
	}
	if dwellMs < 0 {
		return "", 0, fmt.Errorf("mix: 'dwell_ms' must be >= 0")
	}
	return station, dwellMs, nil
}

func (b *bartender) handleStir(ctx context.Context, raw any) (map[string]any, error) {
	station, dwellMs, err := parseStir(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.stir(ctx, station, dwellMs); err != nil {
		return nil, err
	}
	return map[string]any{
		"station":     station,
		"dwell_ms":    dwellMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseStir(raw any) (string, int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("stir: expected object with 'station' and 'dwell_ms', got %T", raw)
	}
	station, _ := m["station"].(string)
	if station == "" {
		return "", 0, fmt.Errorf("stir: 'station' is required")
	}
	var dwellMs int
	switch v := m["dwell_ms"].(type) {
	case float64:
		dwellMs = int(v)
	case int:
		dwellMs = v
	default:
		return "", 0, fmt.Errorf("stir: 'dwell_ms' must be a number")
	}
	if dwellMs < 0 {
		return "", 0, fmt.Errorf("stir: 'dwell_ms' must be >= 0")
	}
	return station, dwellMs, nil
}

// handleAttachArm2Strainer virtually attaches the configured arm2 strainer geometry to arm-2's
// gripper. Needed when use_pickup_sequence is on (no auto-attach at init) but the operator has
// physically mounted the strainer and wants to run strainer-during-pour.
func (b *bartender) handleAttachArm2Strainer(ctx context.Context) (map[string]any, error) {
	if b.cfg.Arm2HeldStrainerGeometry == nil {
		return nil, fmt.Errorf("attach_arm2_strainer: arm2_held_strainer_geometry is not configured")
	}
	if err := b.attachArm2HeldStrainer(ctx); err != nil {
		return nil, fmt.Errorf("attach_arm2_strainer: %w", err)
	}
	return map[string]any{"attached": "strainer"}, nil
}

// handleDetachArm2Strainer is the symmetric detach. Also detaches a cap if one's attached, since
// both use the same arm2 held-geometry slot.
func (b *bartender) handleDetachArm2Strainer() (map[string]any, error) {
	b.detachArm2HeldStrainer()
	return map[string]any{"detached": "arm2_held"}, nil
}

func (b *bartender) handleTwoArmShake(ctx context.Context, raw any) (map[string]any, error) {
	cycles, err := parseTwoArmShake(raw)
	if err != nil {
		return nil, err
	}
	// Async: shake takes 60s+ end-to-end (slow descent dominates), so block-until-done
	// exceeds the gRPC DoCommand timeout. Detach from the client's ctx so the shake
	// outlives the response, keep the claim held until the goroutine finishes, and let
	// the module's own cancel path (cancelFunc, stored by claim) stop it.
	bgCtx := ctxWithOrderID(context.Background(), "manual-"+time.Now().UTC().Format("20060102_150405"))
	bgCtx, done, err := b.claim(bgCtx)
	if err != nil {
		return nil, err
	}
	go func() {
		defer done()
		start := time.Now()
		if err := b.twoArmShake(bgCtx, cycles); err != nil {
			b.logger.Errorf("two_arm_shake background: %v", err)
			return
		}
		b.logger.Infof("two_arm_shake completed in %s", time.Since(start).Round(time.Millisecond))
	}()
	return map[string]any{
		"status": "started",
		"cycles": cycles,
	}, nil
}

// parseTwoArmShake accepts {} (use configured default cycles) or {"cycles": N}.
func parseTwoArmShake(raw any) (int, error) {
	if raw == nil {
		return 0, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return 0, fmt.Errorf("two_arm_shake: expected object (possibly empty), got %T", raw)
	}
	v, present := m["cycles"]
	if !present {
		return 0, nil
	}
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0, fmt.Errorf("two_arm_shake: 'cycles' must be >= 0")
		}
		return int(n), nil
	case int:
		if n < 0 {
			return 0, fmt.Errorf("two_arm_shake: 'cycles' must be >= 0")
		}
		return n, nil
	default:
		return 0, fmt.Errorf("two_arm_shake: 'cycles' must be a number")
	}
}

func (b *bartender) handlePourFromShaker(ctx context.Context, raw any) (map[string]any, error) {
	station, pourMs, err := parsePourFromShaker(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.pourFromShaker(ctx, station, pourMs); err != nil {
		return nil, err
	}
	return map[string]any{
		"station":     station,
		"pour_ms":     pourMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func (b *bartender) handleCleanShaker(ctx context.Context, raw any) (map[string]any, error) {
	req, err := parseCleanShaker(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.cleanShaker(ctx, req); err != nil {
		return nil, err
	}
	return map[string]any{
		"station":           req.station,
		"power_on_delay_ms": req.powerOnDelayMs,
		"dwell_ms":          req.dwellMs,
		"drain_ms":          req.drainMs,
		"duration_ms":       time.Since(start).Milliseconds(),
	}, nil
}

func (b *bartender) handleFridgeDoor(ctx context.Context, swing func(context.Context) error) (map[string]any, error) {
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := swing(ctx); err != nil {
		return nil, err
	}
	return map[string]any{
		"open_degs":   b.fridgeDoorOpenDegs(),
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseCleanShaker(raw any) (cleanShakerRequest, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return cleanShakerRequest{}, fmt.Errorf("clean_shaker: expected object with 'station' and 'dwell_ms', got %T", raw)
	}
	req := cleanShakerRequest{}
	req.station, _ = m["station"].(string)
	if req.station == "" {
		return cleanShakerRequest{}, fmt.Errorf("clean_shaker: 'station' is required")
	}
	var err error
	if req.dwellMs, err = intField(m, "dwell_ms"); err != nil {
		return cleanShakerRequest{}, fmt.Errorf("clean_shaker: %w", err)
	}
	if req.powerOnDelayMs, err = optionalIntField(m, "power_on_delay_ms"); err != nil {
		return cleanShakerRequest{}, fmt.Errorf("clean_shaker: %w", err)
	}
	if req.drainMs, err = optionalIntField(m, "drain_ms"); err != nil {
		return cleanShakerRequest{}, fmt.Errorf("clean_shaker: %w", err)
	}
	return req, nil
}

func (b *bartender) handleFindAndPourFromShaker(ctx context.Context, raw any) (map[string]any, error) {
	pourMs, err := parseFindAndPourFromShaker(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	poured, skipped, err := b.findAndPourFromShaker(ctx, pourMs)
	if err != nil {
		return nil, err
	}
	pouredResp := make([]any, len(poured))
	for i, g := range poured {
		pouredResp[i] = foundGlassResponse(g)
	}
	skippedResp := make([]any, len(skipped))
	for i, s := range skipped {
		r := foundGlassResponse(s.glass)
		r["reason"] = s.reason
		skippedResp[i] = r
	}
	return map[string]any{
		"glasses":     pouredResp,
		"skipped":     skippedResp,
		"station":     b.cfg.servingStation(),
		"pour_ms":     pourMs,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseFindAndPourFromShaker(raw any) (int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return 0, fmt.Errorf("find_and_pour_from_shaker: expected object with 'pour_ms', got %T", raw)
	}
	var pourMs int
	switch v := m["pour_ms"].(type) {
	case float64:
		pourMs = int(v)
	case int:
		pourMs = v
	default:
		return 0, fmt.Errorf("find_and_pour_from_shaker: 'pour_ms' must be a number")
	}
	if pourMs < 0 {
		return 0, fmt.Errorf("find_and_pour_from_shaker: 'pour_ms' must be >= 0")
	}
	return pourMs, nil
}

func parsePourFromShaker(raw any) (string, int, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("pour_from_shaker: expected object with 'station' and 'pour_ms', got %T", raw)
	}
	station, _ := m["station"].(string)
	if station == "" {
		return "", 0, fmt.Errorf("pour_from_shaker: 'station' is required")
	}
	var pourMs int
	switch v := m["pour_ms"].(type) {
	case float64:
		pourMs = int(v)
	case int:
		pourMs = v
	default:
		return "", 0, fmt.Errorf("pour_from_shaker: 'pour_ms' must be a number")
	}
	if pourMs < 0 {
		return "", 0, fmt.Errorf("pour_from_shaker: 'pour_ms' must be >= 0")
	}
	return station, pourMs, nil
}

func (b *bartender) handlePourIntoShaker(ctx context.Context, raw any) (map[string]any, error) {
	bottle, oz, err := parsePourIntoShaker(raw)
	if err != nil {
		return nil, err
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.pourIntoShaker(ctx, bottle, oz); err != nil {
		return nil, err
	}
	return map[string]any{
		"bottle":      bottle,
		"oz":          oz,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parsePourIntoShaker(raw any) (string, float64, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", 0, fmt.Errorf("pour_into_shaker: expected object with 'bottle' and 'oz', got %T", raw)
	}
	bottle, _ := m["bottle"].(string)
	if bottle == "" {
		return "", 0, fmt.Errorf("pour_into_shaker: 'bottle' is required")
	}
	var oz float64
	switch v := m["oz"].(type) {
	case float64:
		oz = v
	case int:
		oz = float64(v)
	default:
		return "", 0, fmt.Errorf("pour_into_shaker: 'oz' must be a number")
	}
	if oz <= 0 {
		return "", 0, fmt.Errorf("pour_into_shaker: 'oz' must be > 0")
	}
	return bottle, oz, nil
}

func (b *bartender) handleGetRecipes() (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	recipes := b.dataStore.Recipes()
	out := make([]any, 0, len(recipes))
	for _, r := range recipes {
		m, err := recipeWithCanDouble(r)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return map[string]any{"recipes": out}, nil
}

// The DoCommand converter nests embedded structs, so can_double goes on a map copy.
func recipeWithCanDouble(r Recipe) (map[string]any, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("get_recipes: marshal %q: %w", r.ID, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("get_recipes: unmarshal %q: %w", r.ID, err)
	}
	m["can_double"] = canDouble(r)
	return m, nil
}

func (b *bartender) handleGetBottles() (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	assignments := b.dataStore.SlotAssignments()
	ingredients := make([]any, 0, len(assignments))
	for _, ingredient := range assignments {
		ingredients = append(ingredients, ingredient)
	}
	return map[string]any{"bottles": ingredients}, nil
}

func (b *bartender) handleGetInventory() (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	raw := b.dataStore.GetInventory()
	assignments := b.dataStore.SlotAssignments()
	pourerOz := b.dataStore.PourerOz()
	categories := b.dataStore.Categories()
	whiskeyProfiles := b.dataStore.WhiskeyProfiles()
	ingredientToSlot := make(map[string]string, len(assignments))
	for slot, ingredient := range assignments {
		ingredientToSlot[ingredient] = slot
	}
	decorate := func(entry map[string]any, ingredient string) {
		if oz, ok := pourerOz[ingredient]; ok {
			entry["pourer_oz"] = oz
		}
		if cat, ok := categories[ingredient]; ok && cat != "" {
			entry["category"] = cat
		}
		if wp, ok := whiskeyProfiles[ingredient]; ok {
			entry["whiskey_profile"] = wp
		}
	}
	ingredients := make(map[string]any, len(raw.Ingredients)+len(ingredientToSlot))
	for ingredient, stock := range raw.Ingredients {
		slot, hasSlot := ingredientToSlot[ingredient]
		entry := map[string]any{"in_stock": hasSlot && stock.InStock}
		if hasSlot {
			entry["slot"] = slot
		}
		decorate(entry, ingredient)
		ingredients[ingredient] = entry
	}
	for ingredient, slot := range ingredientToSlot {
		if _, seen := ingredients[ingredient]; seen {
			continue
		}
		entry := map[string]any{"in_stock": false, "slot": slot}
		decorate(entry, ingredient)
		ingredients[ingredient] = entry
	}
	slots := make([]any, 0, len(b.cfg.SlotNames))
	for _, slot := range b.cfg.SlotNames {
		entry := map[string]any{"id": slot}
		if ingredient, ok := assignments[slot]; ok {
			entry["ingredient"] = ingredient
		}
		slots = append(slots, entry)
	}
	return map[string]any{"inventory": map[string]any{"ingredients": ingredients, "slots": slots}}, nil
}

func (b *bartender) handleUpdateSlotAssignment(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_slot_assignment: expected object with 'slot' and 'ingredient', got %T", raw)
	}
	slot, _ := m["slot"].(string)
	ingredient, _ := m["ingredient"].(string)
	if slot == "" {
		return nil, errors.New("update_slot_assignment: 'slot' is required")
	}
	if ingredient == "" {
		return nil, errors.New("update_slot_assignment: 'ingredient' is required; use clear_slot_assignment to empty a slot")
	}
	if !slotKnown(b.cfg.SlotNames, slot) {
		return nil, fmt.Errorf("update_slot_assignment: slot %q is not in slot_names", slot)
	}
	if err := b.dataStore.UpdateSlotAssignment(slot, ingredient); err != nil {
		return nil, err
	}
	return map[string]any{"slot": slot, "ingredient": ingredient}, nil
}

func (b *bartender) handleUpdatePourerOz(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_pourer_oz: expected object with 'ingredient' and 'oz', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	oz, _ := m["oz"].(float64)
	if ingredient == "" {
		return nil, errors.New("update_pourer_oz: 'ingredient' is required")
	}
	if oz <= 0 {
		return nil, errors.New("update_pourer_oz: 'oz' must be > 0")
	}
	if err := b.dataStore.UpdatePourerOz(ingredient, oz); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "oz": oz}, nil
}

func (b *bartender) handleUpdateCategory(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_category: expected object with 'ingredient' and 'category', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	category, _ := m["category"].(string)
	if ingredient == "" {
		return nil, errors.New("update_category: 'ingredient' is required")
	}
	if err := b.dataStore.UpdateCategory(ingredient, category); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "category": category}, nil
}

func (b *bartender) handleUpdateWhiskeyProfile(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_whiskey_profile: expected object with 'ingredient' and 'profile', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	if ingredient == "" {
		return nil, errors.New("update_whiskey_profile: 'ingredient' is required")
	}
	profileRaw, ok := m["profile"].(map[string]any)
	if !ok {
		return nil, errors.New("update_whiskey_profile: 'profile' must be an object")
	}
	profile := WhiskeyProfile{}
	if v, ok := profileRaw["abv"].(float64); ok {
		profile.ABV = v
	}
	if v, ok := profileRaw["region"].(string); ok {
		profile.Region = v
	}
	if v, ok := profileRaw["story"].(string); ok {
		profile.Story = v
	}
	if v, ok := profileRaw["notes"].(string); ok {
		profile.Notes = v
	}
	if v, ok := profileRaw["us"].(string); ok {
		profile.US = v
	}
	if v, ok := profileRaw["style"].(string); ok {
		profile.Style = v
	}
	if arr, ok := profileRaw["profile"].([]any); ok {
		scores := make([]int, 0, len(arr))
		for _, x := range arr {
			n, _ := x.(float64)
			scores = append(scores, int(n))
		}
		profile.Profile = scores
	}
	if err := b.dataStore.UpdateWhiskeyProfile(ingredient, profile); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "profile": profile}, nil
}

func (b *bartender) handleClearWhiskeyProfile(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("clear_whiskey_profile: expected object with 'ingredient', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	if ingredient == "" {
		return nil, errors.New("clear_whiskey_profile: 'ingredient' is required")
	}
	if err := b.dataStore.ClearWhiskeyProfile(ingredient); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "cleared": true}, nil
}

func (b *bartender) handleClearSlotAssignment(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("clear_slot_assignment: expected object with 'slot', got %T", raw)
	}
	slot, _ := m["slot"].(string)
	if slot == "" {
		return nil, errors.New("clear_slot_assignment: 'slot' is required")
	}
	if err := b.dataStore.ClearSlotAssignment(slot); err != nil {
		return nil, err
	}
	return map[string]any{"slot": slot}, nil
}

func slotKnown(slots []string, want string) bool {
	for _, s := range slots {
		if s == want {
			return true
		}
	}
	return false
}

func (b *bartender) handleUpdateInventoryItem(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	ingredient, inStock, err := parseUpdateInventoryItem(raw)
	if err != nil {
		return nil, err
	}
	if err := b.dataStore.UpdateInventoryItem(ingredient, inStock); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "in_stock": inStock}, nil
}

func (b *bartender) handleDeleteInventoryItem(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("delete_inventory_item: expected object with 'ingredient', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	if ingredient == "" {
		return nil, fmt.Errorf("delete_inventory_item: 'ingredient' is required")
	}
	if err := b.dataStore.DeleteInventoryItem(ingredient); err != nil {
		return nil, err
	}
	return map[string]any{"ingredient": ingredient, "deleted": true}, nil
}

func parseUpdateInventoryItem(raw any) (string, bool, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", false, fmt.Errorf("update_inventory_item: expected object with 'ingredient' and 'in_stock', got %T", raw)
	}
	ingredient, _ := m["ingredient"].(string)
	if ingredient == "" {
		return "", false, fmt.Errorf("update_inventory_item: 'ingredient' is required")
	}
	inStock, ok := m["in_stock"].(bool)
	if !ok {
		return "", false, fmt.Errorf("update_inventory_item: 'in_stock' must be a boolean")
	}
	return ingredient, inStock, nil
}

func (b *bartender) handleGetPourMenus() (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	return map[string]any{"pour_menus": b.dataStore.PourMenus()}, nil
}

func (b *bartender) handleUpdatePourMenus(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	menus, err := parseUpdatePourMenus(raw)
	if err != nil {
		return nil, err
	}
	if err := b.dataStore.UpdatePourMenus(menus); err != nil {
		return nil, err
	}
	return map[string]any{"count": len(menus)}, nil
}

func parseUpdatePourMenus(raw any) ([]PourMenu, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_pour_menus: expected object with 'pour_menus', got %T", raw)
	}
	menusRaw, ok := m["pour_menus"]
	if !ok {
		return nil, fmt.Errorf("update_pour_menus: 'pour_menus' is required")
	}
	bytes, err := json.Marshal(menusRaw)
	if err != nil {
		return nil, fmt.Errorf("update_pour_menus: marshal pour_menus: %w", err)
	}
	var menus []PourMenu
	if err := json.Unmarshal(bytes, &menus); err != nil {
		return nil, fmt.Errorf("update_pour_menus: invalid pour_menus shape: %w", err)
	}
	return menus, nil
}

func (b *bartender) handleGetGlasses() (map[string]any, error) {
	glasses := b.cfg.Glasses
	if glasses == nil {
		glasses = []Glass{}
	}
	return jsonMap(map[string]any{"glasses": glasses}, "get_glasses")
}

// jsonMap round-trips v through JSON so DoCommand sees plain maps keyed by json tag names.
func jsonMap(v any, cmd string) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cmd, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", cmd, err)
	}
	return out, nil
}

func (b *bartender) handleUpdateRecipes(raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	recipes, err := parseUpdateRecipes(raw)
	if err != nil {
		return nil, err
	}
	if bad := unknownGlassRefs(recipes, b.cfg.Glasses); len(bad) > 0 {
		return nil, fmt.Errorf("update_recipes: not in the bartender's glasses config: %s", strings.Join(bad, "; "))
	}
	if err := b.dataStore.UpdateRecipes(recipes); err != nil {
		return nil, err
	}
	return map[string]any{"count": len(recipes)}, nil
}

func parseUpdateRecipes(raw any) ([]Recipe, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("update_recipes: expected object with 'recipes', got %T", raw)
	}
	recipesRaw, ok := m["recipes"]
	if !ok {
		return nil, fmt.Errorf("update_recipes: 'recipes' is required")
	}
	bytes, err := json.Marshal(recipesRaw)
	if err != nil {
		return nil, fmt.Errorf("update_recipes: marshal recipes: %w", err)
	}
	var recipes []Recipe
	if err := json.Unmarshal(bytes, &recipes); err != nil {
		return nil, fmt.Errorf("update_recipes: invalid recipes shape: %w", err)
	}
	return recipes, nil
}

func (b *bartender) handleStrainer(
	ctx context.Context, name string, raw any, run func(context.Context, toggleswitch.Switch) error,
) (map[string]any, error) {
	strainFlow, err := b.parseStrainFlow(name, raw)
	if err != nil {
		return nil, err
	}
	flowSw, err := b.findSwitch(strainFlow)
	if err != nil {
		return nil, fmt.Errorf("%s: strain_flow switch %q: %w", name, strainFlow, err)
	}
	ctx = ctxWithOrderID(ctx, "manual-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := run(ctx, flowSw); err != nil {
		return nil, err
	}
	return map[string]any{
		"strain_flow": strainFlow,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

// parseStrainFlow reads an optional strain_flow, falling back to recipe_defaults.strain_flow.
func (b *bartender) parseStrainFlow(name string, raw any) (string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("%s: expected object, got %T", name, raw)
	}
	if strainFlow, _ := m["strain_flow"].(string); strainFlow != "" {
		return strainFlow, nil
	}
	if d := b.cfg.RecipeDefaults; d != nil && d.StrainFlow != "" {
		return d.StrainFlow, nil
	}
	return "", fmt.Errorf("%s: 'strain_flow' is required when recipe_defaults.strain_flow is unset", name)
}

func intField(m map[string]any, name string) (int, error) {
	v, ok := m[name]
	if !ok {
		return 0, fmt.Errorf("'%s' is required", name)
	}
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0, fmt.Errorf("'%s' must be >= 0", name)
		}
		return int(n), nil
	case int:
		if n < 0 {
			return 0, fmt.Errorf("'%s' must be >= 0", name)
		}
		return n, nil
	default:
		return 0, fmt.Errorf("'%s' must be a number", name)
	}
}

func optionalIntField(m map[string]any, name string) (int, error) {
	if m[name] == nil {
		return 0, nil
	}
	return intField(m, name)
}

func (b *bartender) handleMakeCocktail(_ context.Context, raw any) (map[string]any, error) {
	if err := b.checkParkingClear(); err != nil {
		return nil, err
	}
	if err := b.checkFridgeDoorShut(); err != nil {
		return nil, err
	}
	drinkID, recipe, quantity, double, err := parseMakeCocktail(raw)
	if err != nil {
		return nil, err
	}
	if recipe == nil {
		if drinkID == "" {
			return nil, errors.New("make_cocktail: either drink_id or recipe is required")
		}
		if b.dataStore == nil {
			return nil, errDataStoreNotConfigured
		}
		for _, r := range b.dataStore.Recipes() {
			if r.ID == drinkID {
				rc := r
				recipe = &rc
				break
			}
		}
		if recipe == nil {
			return nil, fmt.Errorf("make_cocktail: recipe %q not found", drinkID)
		}
	}
	if b.cfg.RecipeDefaults == nil {
		return nil, errors.New("make_cocktail: recipe_defaults not configured on bartender service")
	}

	name := recipe.Name
	if name == "" {
		name = drinkID
	}
	plan, err := planDrink(name, *recipe, double)
	if err != nil {
		return nil, fmt.Errorf("make_cocktail: %w", err)
	}
	if plan.glass, err = servingGlass(*recipe, plan.double, b.cfg.Glasses); err != nil {
		return nil, fmt.Errorf("make_cocktail: %w", err)
	}
	if err := checkGlassFits(plan.glass, plan.steps, plan.double); err != nil {
		return nil, fmt.Errorf("make_cocktail: %w", err)
	}
	if plan.glass != nil {
		plan.servePhase = "Serving into the " + strings.ToLower(plan.glass.Name) + " glass"
	}
	if err := b.validateSteps(plan.steps); err != nil {
		return nil, err
	}
	displayName := plan.title
	if quantity > 1 {
		displayName = fmt.Sprintf("%s × %d", plan.title, quantity)
	}
	o := order.NewOrder(displayName)
	o.Double = plan.double
	o.Quantity = quantity
	if plan.glass != nil {
		o.Glass = plan.glass.Name
	}
	payload, err := newCocktailJob(plan, quantity)
	if err != nil {
		return nil, fmt.Errorf("make_cocktail: %w", err)
	}
	o.Payload = payload
	ahead, err := b.queue.Enqueue(o)
	if err != nil {
		return nil, fmt.Errorf("make_cocktail: %w", err)
	}

	return map[string]any{
		"order_id":    o.ID,
		"drink_id":    drinkID,
		"drink":       name,
		"title":       displayName,
		"double":      plan.double,
		"quantity":    quantity,
		"glass":       o.Glass,
		"ahead":       ahead,
		"enqueued_at": o.EnqueuedAt.UTC().Format(time.RFC3339),
	}, nil
}

func parseMakeCocktail(raw any) (string, *Recipe, int, bool, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", nil, 0, false, fmt.Errorf("make_cocktail: expected object with 'drink_id' or 'recipe', got %T", raw)
	}
	drinkID, _ := m["drink_id"].(string)
	recipeRaw, hasRecipe := m["recipe"]
	if drinkID == "" && !hasRecipe {
		return "", nil, 0, false, fmt.Errorf("make_cocktail: either 'drink_id' or 'recipe' is required")
	}
	quantity := 1
	if q, ok := m["quantity"].(float64); ok {
		quantity = int(q)
	}
	if quantity < 1 {
		quantity = 1
	}
	if quantity > 4 {
		quantity = 4
	}
	double := false
	if v, ok := m["double"]; ok {
		if double, ok = v.(bool); !ok {
			return "", nil, 0, false, fmt.Errorf("make_cocktail: 'double' must be a bool, got %T", v)
		}
	}
	if double && quantity > 1 {
		return "", nil, 0, false, fmt.Errorf("make_cocktail: 'double' can't be combined with 'quantity' > 1")
	}
	if !hasRecipe {
		return drinkID, nil, quantity, double, nil
	}
	bytes, err := json.Marshal(recipeRaw)
	if err != nil {
		return "", nil, 0, false, fmt.Errorf("make_cocktail: marshal recipe: %w", err)
	}
	var recipe Recipe
	if err := json.Unmarshal(bytes, &recipe); err != nil {
		return "", nil, 0, false, fmt.Errorf("make_cocktail: invalid recipe shape: %w", err)
	}
	return drinkID, &recipe, quantity, double, nil
}

func parseExecuteAction(raw any) (string, error) {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return "", fmt.Errorf("execute_action: pose name is required")
		}
		return v, nil
	case map[string]any:
		pose, _ := v["pose"].(string)
		if pose == "" {
			return "", fmt.Errorf("execute_action: 'pose' is required")
		}
		return pose, nil
	default:
		return "", fmt.Errorf("execute_action: expected string or object with 'pose', got %T", raw)
	}
}

func (b *bartender) handleStockBottle(ctx context.Context, raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	slot, ingredient, err := parseStockBottle(raw)
	if err != nil {
		return nil, err
	}
	if !slotKnown(b.cfg.SlotNames, slot) {
		return nil, fmt.Errorf("stock_bottle: slot %q is not in slot_names", slot)
	}
	ctx = ctxWithOrderID(ctx, "stock-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.stockBottle(ctx, slot); err != nil {
		return nil, err
	}
	if err := b.dataStore.UpdateSlotAssignment(slot, ingredient); err != nil {
		return nil, err
	}
	return map[string]any{
		"slot":        slot,
		"ingredient":  ingredient,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseStockBottle(raw any) (string, string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", "", fmt.Errorf("stock_bottle: expected object with 'slot' and 'ingredient', got %T", raw)
	}
	slot, _ := m["slot"].(string)
	ingredient, _ := m["ingredient"].(string)
	if slot == "" {
		return "", "", errors.New("stock_bottle: 'slot' is required")
	}
	if ingredient == "" {
		return "", "", errors.New("stock_bottle: 'ingredient' is required")
	}
	return slot, ingredient, nil
}

func (b *bartender) handleRetrieveBottle(ctx context.Context, raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	slot, err := parseRetrieveBottle(raw)
	if err != nil {
		return nil, err
	}
	if !slotKnown(b.cfg.SlotNames, slot) {
		return nil, fmt.Errorf("retrieve_bottle: slot %q is not in slot_names", slot)
	}
	ctx = ctxWithOrderID(ctx, "retrieve-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.retrieveBottle(ctx, slot); err != nil {
		return nil, err
	}
	if err := b.dataStore.ClearSlotAssignment(slot); err != nil {
		return nil, err
	}
	return map[string]any{
		"slot":        slot,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseRetrieveBottle(raw any) (string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("retrieve_bottle: expected object with 'slot', got %T", raw)
	}
	slot, _ := m["slot"].(string)
	if slot == "" {
		return "", errors.New("retrieve_bottle: 'slot' is required")
	}
	return slot, nil
}

func (b *bartender) handleMoveBottle(ctx context.Context, raw any) (map[string]any, error) {
	if b.dataStore == nil {
		return nil, errDataStoreNotConfigured
	}
	from, to, err := parseMoveBottle(raw)
	if err != nil {
		return nil, err
	}
	if !slotKnown(b.cfg.SlotNames, from) {
		return nil, fmt.Errorf("move_bottle: slot %q is not in slot_names", from)
	}
	if !slotKnown(b.cfg.SlotNames, to) {
		return nil, fmt.Errorf("move_bottle: slot %q is not in slot_names", to)
	}
	assignments := b.dataStore.SlotAssignments()
	ingredient, ok := assignments[from]
	if !ok {
		return nil, fmt.Errorf("move_bottle: slot %q is empty", from)
	}
	if _, taken := assignments[to]; taken {
		return nil, fmt.Errorf("move_bottle: slot %q is already occupied", to)
	}
	ctx = ctxWithOrderID(ctx, "move-"+time.Now().UTC().Format("20060102_150405"))
	ctx, done, err := b.claim(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	start := time.Now()
	if err := b.moveBottle(ctx, from, to); err != nil {
		return nil, err
	}
	if err := b.dataStore.ClearSlotAssignment(from); err != nil {
		return nil, err
	}
	if err := b.dataStore.UpdateSlotAssignment(to, ingredient); err != nil {
		return nil, err
	}
	return map[string]any{
		"from":        from,
		"to":          to,
		"ingredient":  ingredient,
		"duration_ms": time.Since(start).Milliseconds(),
	}, nil
}

func parseMoveBottle(raw any) (string, string, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return "", "", fmt.Errorf("move_bottle: expected object with 'from' and 'to', got %T", raw)
	}
	from, _ := m["from"].(string)
	to, _ := m["to"].(string)
	if from == "" {
		return "", "", errors.New("move_bottle: 'from' is required")
	}
	if to == "" {
		return "", "", errors.New("move_bottle: 'to' is required")
	}
	if from == to {
		return "", "", errors.New("move_bottle: 'from' and 'to' must differ")
	}
	return from, to, nil
}
