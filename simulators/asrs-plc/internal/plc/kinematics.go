package plc

import (
	"math"
	"time"
)

// Kinematics simulates Gantry (Y) and Lifter (Z) movement in millimeters.
// Z uses top-zero coordinates: clearanceZ (0 mm) is at the top, increasing downward toward lower levels and ports.
type Kinematics struct {
	posY       float64
	posZ       float64
	speedYPerS float64
	speedZPerS float64
}

// NewKinematics creates an axis motion simulator starting at the given Home (startY, startZ).
func NewKinematics(speedY, speedZ float64, startY, startZ int32) *Kinematics {
	return &Kinematics{
		posY:       float64(startY),
		posZ:       float64(startZ),
		speedYPerS: speedY,
		speedZPerS: speedZ,
	}
}

// MoveToSlot moves the crane safely under top-zero overhead rules with aisle-to-slot lateral entry/exit:
// 1) If already at (targetSlotY, targetZ) within tolerances -> done.
// 2) If already at targetZ and inside [targetAisleY..targetSlotY], slide horizontally along Y into targetSlotY ("Y_ENTER_SLOT").
// 3) If already at targetAisleY, adjust Z vertically to targetZ ("Z_DESCEND" / "Z_ASCEND" / "Z_CLEARANCE_UP").
// 4) Before moving across aisles when Z > clearanceZ + tolZ:
//   - If inside a rack/port slot, retreat horizontally to exitAisleY at current Z first ("Y_EXIT_SLOT").
//   - Otherwise lift Z up to clearanceZ (0 mm) while keeping Y steady ("Z_CLEARANCE_UP").
// 5) Once Z <= clearanceZ + tolZ, travel horizontally along Y to targetAisleY ("Y_TRAVEL").
func (k *Kinematics) MoveToSlot(
	targetAisleY, targetSlotY, targetZ, clearanceZ, tolY, tolZ int32,
	dt time.Duration,
	slotExitCheck func(curY, tolY int32) (inSlot bool, exitAisleY int32),
) (arrived bool, motionAxis string) {
	sec := dt.Seconds()
	curY, curZ := k.Rounded()

	if absInt32(curY-targetSlotY) <= tolY && absInt32(curZ-targetZ) <= tolZ {
		return true, "IDLE"
	}

	minSlotY := targetAisleY
	maxSlotY := targetSlotY
	if minSlotY > maxSlotY {
		minSlotY, maxSlotY = maxSlotY, minSlotY
	}
	if absInt32(curZ-targetZ) <= tolZ && curY >= minSlotY-tolY && curY <= maxSlotY+tolY && absInt32(targetSlotY-targetAisleY) > tolY {
		k.posY = stepAxis(k.posY, float64(targetSlotY), k.speedYPerS*sec)
		newY, _ := k.Rounded()
		if absInt32(newY-targetSlotY) <= tolY {
			return true, "IDLE"
		}
		return false, "Y_ENTER_SLOT"
	}

	if absInt32(curY-targetAisleY) <= tolY {
		prevZ := k.posZ
		k.posZ = stepAxis(k.posZ, float64(targetZ), k.speedZPerS*sec)
		_, newZ := k.Rounded()
		if absInt32(newZ-targetZ) <= tolZ && absInt32(targetSlotY-targetAisleY) <= tolY {
			return true, "IDLE"
		}
		if float64(targetZ) > prevZ {
			return false, "Z_DESCEND"
		}
		if targetZ <= clearanceZ {
			return false, "Z_CLEARANCE_UP"
		}
		return false, "Z_ASCEND"
	}

	if curZ > clearanceZ+tolZ {
		if slotExitCheck != nil {
			if inSlot, exitAisleY := slotExitCheck(curY, tolY); inSlot && absInt32(curY-exitAisleY) > tolY {
				k.posY = stepAxis(k.posY, float64(exitAisleY), k.speedYPerS*sec)
				return false, "Y_EXIT_SLOT"
			}
		}
		k.posZ = stepAxis(k.posZ, float64(clearanceZ), k.speedZPerS*sec)
		return false, "Z_CLEARANCE_UP"
	}

	k.posY = stepAxis(k.posY, float64(targetAisleY), k.speedYPerS*sec)
	return false, "Y_TRAVEL"
}

// MoveToHome safely retreats from any rack/port slot to its aisle first, pulls Z up to clearanceZ (0 mm),
// and then travels along Y to (homeY, homeZ).
func (k *Kinematics) MoveToHome(
	homeY, homeZ, clearanceZ, tolY, tolZ int32,
	dt time.Duration,
	slotExitCheck func(curY, tolY int32) (inSlot bool, exitAisleY int32),
) (arrived bool, motionAxis string) {
	sec := dt.Seconds()
	curY, curZ := k.Rounded()

	if absInt32(curY-homeY) <= tolY && absInt32(curZ-homeZ) <= tolZ {
		return true, "IDLE"
	}

	if curZ > clearanceZ+tolZ {
		if slotExitCheck != nil {
			if inSlot, exitAisleY := slotExitCheck(curY, tolY); inSlot && absInt32(curY-exitAisleY) > tolY {
				k.posY = stepAxis(k.posY, float64(exitAisleY), k.speedYPerS*sec)
				return false, "Y_EXIT_SLOT"
			}
		}
		k.posZ = stepAxis(k.posZ, float64(clearanceZ), k.speedZPerS*sec)
		return false, "Z_CLEARANCE_UP"
	}

	if absInt32(curY-homeY) > tolY {
		k.posY = stepAxis(k.posY, float64(homeY), k.speedYPerS*sec)
		return false, "Y_TRAVEL"
	}

	prevZ := k.posZ
	k.posZ = stepAxis(k.posZ, float64(homeZ), k.speedZPerS*sec)
	_, newZ := k.Rounded()
	if absInt32(newZ-homeZ) <= tolZ {
		return true, "IDLE"
	}
	if float64(homeZ) > prevZ {
		return false, "Z_DESCEND"
	}
	return false, "Z_ASCEND"
}

// Rounded returns current integer coordinates (Position_Gantry, Position_Lifter) in mm.
func (k *Kinematics) Rounded() (int32, int32) {
	return int32(math.Round(k.posY)), int32(math.Round(k.posZ))
}

// SetPosition teleports axes to explicit coordinates (for initial_state or test setup).
func (k *Kinematics) SetPosition(y, z int32) {
	k.posY = float64(y)
	k.posZ = float64(z)
}

func stepAxis(current, target, maxDelta float64) float64 {
	diff := target - current
	if math.Abs(diff) <= maxDelta {
		return target
	}
	if diff > 0 {
		return current + maxDelta
	}
	return current - maxDelta
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
