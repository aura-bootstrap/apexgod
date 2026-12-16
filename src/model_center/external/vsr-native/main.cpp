#include <windows.h>
#include <shellapi.h>

#include <cstdio>
#include <iostream>
#include <string>
#include <vector>

#include <nlohmann/json.hpp>

#include "job.h"
#include "pipeline.h"

#ifndef VSR_NATIVE_VERSION
#define VSR_NATIVE_VERSION "vsr-1.4.0-native-v1"
#endif
#ifndef VSR_NATIVE_GPU_BACKEND
#define VSR_NATIVE_GPU_BACKEND "none"
#endif

namespace {

std::vector<std::string> unicode_argv() {
    int argc = 0;
    LPWSTR* wide = CommandLineToArgvW(GetCommandLineW(), &argc);
    if (wide == nullptr) {
        throw std::runtime_error("argv_unavailable");
    }
    std::vector<std::string> out;
    out.reserve(static_cast<size_t>(argc));
    for (int i = 0; i < argc; ++i) {
        int needed = WideCharToMultiByte(CP_UTF8, 0, wide[i], -1, nullptr, 0, nullptr, nullptr);
        if (needed <= 0) {
            LocalFree(wide);
            throw std::runtime_error("argv_encoding");
        }
        std::string value(static_cast<size_t>(needed), '\0');
        WideCharToMultiByte(CP_UTF8, 0, wide[i], -1, value.data(), needed, nullptr, nullptr);
        value.pop_back();
        out.push_back(std::move(value));
    }
    LocalFree(wide);
    return out;
}

nlohmann::json component_info() {
    return {
        {"schema", 1},
        {"component_id", "vsr-runner"},
        {"version", VSR_NATIVE_VERSION},
        {"os", "windows"},
        {"arch", "amd64"},
        {"entry_type", "executable"},
        {"packaging", "native"},
        {"protocols", {"subtitle_remove/v1"}},
        {"native", true},
        {"gpu_backend", VSR_NATIVE_GPU_BACKEND},
        {"inference", "not_tested"},
    };
}

} // namespace

int main() {
    std::vector<std::string> args;
    try {
        args = unicode_argv();
    } catch (const std::exception& error) {
        std::cerr << error.what() << '\n';
        return 1;
    }
    if (args.size() == 2 && args[1] == "--component-info") {
        std::cout << component_info().dump() << '\n';
        return 0;
    }
    if (args.size() != 3 || args[1] != "--job") {
        std::cerr << "usage: vsr-runner --component-info | --job <job.json>\n";
        return 2;
    }
    try {
        vsr::Job job = vsr::load_job(vsr::path_from_utf8(args[2]));
        vsr::execute(job);
        return 0;
    } catch (const std::exception& error) {
        std::cout << "{\"error\":\"subtitle_remove_failed\"}" << '\n';
        std::cout.flush();
        std::cerr << typeid(error).name() << ": " << error.what() << '\n';
        return 1;
    } catch (...) {
        std::cout << "{\"error\":\"subtitle_remove_failed\"}" << '\n';
        std::cout.flush();
        std::cerr << "unknown_failure\n";
        return 1;
    }
}
