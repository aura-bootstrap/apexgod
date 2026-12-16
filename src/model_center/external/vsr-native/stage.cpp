#include "stage.h"

#include <algorithm>
#include <fstream>
#include <regex>

#include "job.h"

namespace vsr {
namespace {

struct Part {
    std::filesystem::path path;
    int index = 0;
};

void link_file(const std::filesystem::path& source, const std::filesystem::path& target) {
    std::filesystem::create_directories(target.parent_path());
    std::error_code ec;
    std::filesystem::create_hard_link(source, target, ec);
    if (ec) {
        std::filesystem::copy_file(source, target, std::filesystem::copy_options::overwrite_existing, ec);
        if (ec) throw JobError("model_stage_failed");
    }
}

bool numbered_part(const std::filesystem::path& path, std::string& stem, int& index, std::string& suffix) {
    static const std::regex pattern(R"(^(.*)_(\d+)(\.[^.]+)$)");
    std::smatch match;
    std::string name = path.filename().string();
    if (!std::regex_match(name, match, pattern)) return false;
    stem = match[1].str();
    index = std::stoi(match[2].str());
    suffix = match[3].str();
    return true;
}

void stage_asset(const std::vector<std::filesystem::path>& paths, const std::filesystem::path& target) {
    std::filesystem::create_directories(target);
    std::map<std::pair<std::string, std::string>, std::vector<Part>> grouped;
    for (const auto& path : paths) {
        std::string stem, suffix;
        int index = 0;
        if (numbered_part(path, stem, index, suffix)) {
            grouped[{stem, suffix}].push_back({path, index});
        } else {
            link_file(path, target / path.filename());
        }
    }
    for (const auto& [key, parts] : grouped) {
        std::vector<int> actual;
        for (const auto& part : parts) actual.push_back(part.index);
        std::sort(actual.begin(), actual.end());
        for (size_t i = 0; i < actual.size(); ++i) {
            if (actual[i] != static_cast<int>(i + 1)) throw JobError("invalid_model_parts");
        }
        std::vector<Part> ordered = parts;
        std::sort(ordered.begin(), ordered.end(), [](const Part& a, const Part& b) { return a.index < b.index; });
        std::ofstream output(target / (key.first + key.second), std::ios::binary);
        if (!output) throw JobError("model_stage_failed");
        for (const auto& part : ordered) {
            std::ifstream input(part.path, std::ios::binary);
            if (!input) throw JobError("model_stage_failed");
            output << input.rdbuf();
        }
        output.flush();
        if (!output) throw JobError("model_stage_failed");
    }
}

} // namespace

std::map<std::string, std::filesystem::path> stage_models(
    const std::map<std::string, std::vector<std::filesystem::path>>& models,
    const std::filesystem::path& root) {
    std::map<std::string, std::filesystem::path> staged;
    for (const auto& [asset_id, paths] : models) {
        auto target = root / asset_id;
        stage_asset(paths, target);
        for (const auto& name : required_model_files(asset_id)) {
            std::error_code ec;
            auto file = target / name;
            if (!std::filesystem::is_regular_file(file, ec) || std::filesystem::file_size(file, ec) == 0) {
                throw JobError("model_incomplete");
            }
        }
        staged[asset_id] = target;
    }
    return staged;
}

} // namespace vsr
