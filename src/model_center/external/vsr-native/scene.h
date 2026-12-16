#pragma once

#include <vector>

#include "media.h"

namespace vsr {

// PySceneDetect ContentDetector(threshold=27, min_scene_len=15) equivalent.
// Returns 1-based scene division frame numbers as used by split_range_by_scene.
std::vector<int> scene_division_points(FrameReader& reader, int width, int height);

} // namespace vsr
