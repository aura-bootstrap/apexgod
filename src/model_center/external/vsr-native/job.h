#pragma once

#include <filesystem>
#include <map>
#include <stdexcept>
#include <string>
#include <vector>

namespace vsr {

class JobError : public std::runtime_error {
public:
    using std::runtime_error::runtime_error;
};

struct Job {
    std::filesystem::path input;
    std::filesystem::path output;
    std::string inpaint_mode;
    std::string ocr_model;
    std::string device;
    double band_start = 0.0;
    std::map<std::string, std::vector<std::filesystem::path>> models;
};

std::string ocr_asset_id(const std::string& ocr_model);
std::vector<std::string> required_model_files(const std::string& asset_id);
// All protocol strings are UTF-8; native file APIs need the wide path form.
std::filesystem::path path_from_utf8(const std::string& value);
Job load_job(const std::filesystem::path& path);

} // namespace vsr
