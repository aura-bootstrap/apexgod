#include "job.h"

#include <windows.h>

#include <fstream>
#include <set>

#include <nlohmann/json.hpp>

namespace vsr {
namespace {

using nlohmann::json;

const std::set<std::string> kModes = {"sttn-auto", "sttn-det", "lama", "propainter", "opencv"};
const std::set<std::string> kOcrModels = {"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"};
const std::set<std::string> kAssetIds = {
    "vsr-sttn-auto", "vsr-sttn-det", "vsr-lama", "vsr-propainter",
    "pp-ocrv5-mobile", "pp-ocrv5-server",
};
const std::set<std::string> kJobKeys = {
    "schema", "input", "output", "inpaint_mode", "ocr_model", "device", "band_start", "models",
};

const std::map<std::string, std::vector<std::string>> kRequiredFiles = {
    {"vsr-sttn-auto", {"sttn-auto.ts"}},
    {"vsr-sttn-det", {"sttn-det.ts"}},
    {"vsr-lama", {"big-lama.pt"}},
    {"vsr-propainter", {"ProPainter.ts", "raft-things.ts", "recurrent_flow_completion.ts"}},
    {"pp-ocrv5-mobile", {"inference.onnx"}},
    {"pp-ocrv5-server", {"inference.onnx"}},
};

bool device_valid(const std::string& device) {
    if (device == "cpu" || device == "auto" || device == "cuda") {
        return true;
    }
    if (device.rfind("cuda:", 0) != 0) {
        return false;
    }
    const std::string index = device.substr(5);
    if (index.empty() || index.size() > 3 || (index.size() > 1 && index[0] == '0')) {
        return false;
    }
    unsigned value = 0;
    for (char c : index) {
        if (c < '0' || c > '9') {
            return false;
        }
        value = value * 10 + static_cast<unsigned>(c - '0');
    }
    return value <= 255;
}

bool absolute_path(const json& value) {
    if (!value.is_string()) {
        return false;
    }
    return path_from_utf8(value.get<std::string>()).is_absolute();
}

} // namespace

std::filesystem::path path_from_utf8(const std::string& value) {
    if (value.empty()) {
        throw JobError("invalid_path");
    }
    int needed = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, value.data(), static_cast<int>(value.size()), nullptr, 0);
    if (needed <= 0) {
        throw JobError("invalid_path");
    }
    std::wstring wide(static_cast<size_t>(needed), L'\0');
    MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, value.data(), static_cast<int>(value.size()), wide.data(), needed);
    return std::filesystem::path(std::move(wide));
}

std::string ocr_asset_id(const std::string& ocr_model) {
    return ocr_model == "PP_OCRv5_MOBILE" ? "pp-ocrv5-mobile" : "pp-ocrv5-server";
}

std::vector<std::string> required_model_files(const std::string& asset_id) {
    auto found = kRequiredFiles.find(asset_id);
    if (found == kRequiredFiles.end()) {
        throw JobError("invalid_models");
    }
    return found->second;
}

Job load_job(const std::filesystem::path& path) {
    std::ifstream stream(path, std::ios::binary);
    if (!stream) {
        throw JobError("invalid_job");
    }
    json raw = json::parse(stream, nullptr, false);
    if (raw.is_discarded() || !raw.is_object()) {
        throw JobError("invalid_job");
    }
    std::set<std::string> keys;
    for (auto it = raw.begin(); it != raw.end(); ++it) {
        keys.insert(it.key());
    }
    if (keys != kJobKeys) {
        throw JobError("invalid_job");
    }
    Job job;
    if (!raw["schema"].is_number_integer() || raw["schema"].get<int>() != 1 ||
        !raw["inpaint_mode"].is_string() || kModes.count(raw["inpaint_mode"].get<std::string>()) == 0 ||
        !raw["ocr_model"].is_string() || kOcrModels.count(raw["ocr_model"].get<std::string>()) == 0) {
        throw JobError("invalid_job");
    }
    job.inpaint_mode = raw["inpaint_mode"].get<std::string>();
    job.ocr_model = raw["ocr_model"].get<std::string>();
    if (!raw["device"].is_string()) {
        throw JobError("invalid_device");
    }
    job.device = raw["device"].get<std::string>();
    if (!device_valid(job.device)) {
        throw JobError("invalid_device");
    }
    if (!raw["band_start"].is_number()) {
        throw JobError("invalid_band");
    }
    job.band_start = raw["band_start"].get<double>();
    if (!(job.band_start >= 0.0 && job.band_start < 1.0)) {
        throw JobError("invalid_band");
    }
    if (!raw["models"].is_object()) {
        throw JobError("invalid_models");
    }
    for (auto it = raw["models"].begin(); it != raw["models"].end(); ++it) {
        if (kAssetIds.count(it.key()) == 0) {
            throw JobError("invalid_models");
        }
    }
    std::set<std::string> required;
    if (job.inpaint_mode == "sttn-auto") {
        required.insert("vsr-sttn-auto");
    } else if (job.inpaint_mode == "sttn-det") {
        required.insert("vsr-sttn-det");
    } else if (job.inpaint_mode == "lama") {
        required.insert("vsr-lama");
    } else if (job.inpaint_mode == "propainter") {
        required.insert("vsr-propainter");
        required.insert("vsr-lama");
    }
    if (job.inpaint_mode != "sttn-auto") {
        required.insert(ocr_asset_id(job.ocr_model));
    }
    std::set<std::string> actual;
    for (auto it = raw["models"].begin(); it != raw["models"].end(); ++it) {
        actual.insert(it.key());
    }
    if (actual != required) {
        throw JobError("model_binding_mismatch");
    }
    if (!absolute_path(raw["input"]) || !absolute_path(raw["output"])) {
        throw JobError("invalid_path");
    }
    job.input = path_from_utf8(raw["input"].get<std::string>());
    job.output = path_from_utf8(raw["output"].get<std::string>());
    std::error_code ec;
    if (!std::filesystem::is_regular_file(job.input, ec)) {
        throw JobError("input_not_found");
    }
    for (auto it = raw["models"].begin(); it != raw["models"].end(); ++it) {
        if (!it.value().is_array() || it.value().empty()) {
            throw JobError("empty_model");
        }
        std::vector<std::filesystem::path> paths;
        for (const auto& value : it.value()) {
            if (!value.is_string()) {
                throw JobError("model_not_found");
            }
            std::filesystem::path model = path_from_utf8(value.get<std::string>());
            if (!model.is_absolute() || !std::filesystem::is_regular_file(model, ec)) {
                throw JobError("model_not_found");
            }
            paths.push_back(model);
        }
        job.models.emplace(it.key(), std::move(paths));
    }
    return job;
}

} // namespace vsr
