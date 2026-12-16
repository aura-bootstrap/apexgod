#pragma once

#include <filesystem>
#include <map>
#include <string>
#include <vector>

namespace vsr {

// Materializes model assets into a per-job directory: plain files are hard
// linked (copy fallback) and numbered parts are merged in order.
std::map<std::string, std::filesystem::path> stage_models(
    const std::map<std::string, std::vector<std::filesystem::path>>& models,
    const std::filesystem::path& root);

} // namespace vsr
