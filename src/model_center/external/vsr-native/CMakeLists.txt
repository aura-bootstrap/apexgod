cmake_minimum_required(VERSION 3.24)
project(fengshen_vsr_native LANGUAGES C CXX)
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

set(TORCH_ROOT "" CACHE PATH "Verified LibTorch package root")
set(ONNXRUNTIME_ROOT "" CACHE PATH "Verified ONNX Runtime package root")
set(OpenCV_DIR "" CACHE PATH "Verified static OpenCV install CMake config directory")
set(CLIPPER_ROOT "" CACHE PATH "Verified Clipper2 source root")
set(JSON_HEADER "" CACHE FILEPATH "Verified json.hpp")
set(FFMPEG_EXE "" CACHE FILEPATH "Verified upstream VSR ffmpeg.exe")
set(VSR_TEST_OCR_MODEL "" CACHE FILEPATH "Explicit PP-OCRv5 mobile model for the no-subtitle integration test")
option(VSR_NATIVE_CUDA "Enable the CUDA GPU backend with CPU fallback" OFF)

if(NOT EXISTS "${TORCH_ROOT}/share/cmake/Torch/TorchConfig.cmake" OR
   NOT EXISTS "${ONNXRUNTIME_ROOT}/runtimes/win-x64/native/onnxruntime.lib" OR
   NOT EXISTS "${ONNXRUNTIME_ROOT}/build/native/include/onnxruntime_cxx_api.h" OR
   NOT EXISTS "${CLIPPER_ROOT}/CPP/Clipper2Lib/include/clipper2/clipper.h" OR
   NOT EXISTS "${JSON_HEADER}" OR NOT EXISTS "${FFMPEG_EXE}")
  message(FATAL_ERROR "Offline pinned dependencies required")
endif()
file(SHA256 "${JSON_HEADER}" JSON_SHA)
if(NOT JSON_SHA STREQUAL "aaf127c04cb31c406e5b04a63f1ae89369fccde6d8fa7cdda1ed4f32dfc5de63")
  message(FATAL_ERROR "JSON hash mismatch")
endif()
list(APPEND CMAKE_PREFIX_PATH "${TORCH_ROOT}")
if(VSR_NATIVE_CUDA)
  # The prebuilt LibTorch DLLs carry CUDA; no nvcc toolkit is needed by this C++ client.
  add_library(torch::cudart INTERFACE IMPORTED)
endif()
find_package(Torch REQUIRED)
get_filename_component(OpenCV_INSTALL "${OpenCV_DIR}" DIRECTORY)
set(OpenCV_LIBRARIES "")
foreach(name IN ITEMS opencv_photo4100 opencv_imgproc4100 opencv_core4100 zlib ittnotify)
  find_library(OpenCV_${name}_LIBRARY NAMES ${name} PATHS "${OpenCV_DIR}" NO_DEFAULT_PATH REQUIRED)
  list(APPEND OpenCV_LIBRARIES "${OpenCV_${name}_LIBRARY}")
endforeach()

set(JSON_INCLUDE_DIR "${CMAKE_CURRENT_BINARY_DIR}/generated-include")
file(MAKE_DIRECTORY "${JSON_INCLUDE_DIR}/nlohmann")
configure_file("${JSON_HEADER}" "${JSON_INCLUDE_DIR}/nlohmann/json.hpp" COPYONLY)
set(VSR_NATIVE_VERSION "vsr-1.4.0-native-v1")
set(VSR_NATIVE_GPU_BACKEND "none")
if(VSR_NATIVE_CUDA)
  set(VSR_NATIVE_VERSION "vsr-1.4.0-native-v1-cuda")
  set(VSR_NATIVE_GPU_BACKEND "cuda")
  add_compile_definitions(VSR_NATIVE_CUDA=1)
endif()

file(GLOB CLIPPER_SOURCES "${CLIPPER_ROOT}/CPP/Clipper2Lib/src/*.cpp")
set(VSR_SOURCES main.cpp job.cpp pipeline.cpp media.cpp ocr.cpp detect.cpp inpaint.cpp stage.cpp scene.cpp propainter.cpp ${CLIPPER_SOURCES})
add_executable(vsr-runner ${VSR_SOURCES})
add_executable(vsr-runner-test contract_test.cpp job.cpp)

foreach(target IN ITEMS vsr-runner vsr-runner-test)
  target_include_directories(${target} PRIVATE "${JSON_INCLUDE_DIR}" "${ONNXRUNTIME_ROOT}/build/native/include" "${OpenCV_INSTALL}/include")
  target_compile_definitions(${target} PRIVATE NOMINMAX WIN32_LEAN_AND_MEAN
    VSR_NATIVE_VERSION="${VSR_NATIVE_VERSION}"
    VSR_NATIVE_GPU_BACKEND="${VSR_NATIVE_GPU_BACKEND}")
  if(MSVC)
    target_compile_options(${target} PRIVATE /utf-8 /W4 /EHsc)
  endif()
endforeach()
# LibTorch ships as /MD binaries; the runner must share that CRT while the
# dependency-free contract test stays on the static runtime.
set_property(TARGET vsr-runner PROPERTY MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>DLL")
set_property(TARGET vsr-runner-test PROPERTY MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>")
target_include_directories(vsr-runner SYSTEM PRIVATE ${TORCH_INCLUDE_DIRS} "${CLIPPER_ROOT}/CPP/Clipper2Lib/include")
target_compile_options(vsr-runner PRIVATE /bigobj)
target_link_libraries(vsr-runner PRIVATE ${TORCH_LIBRARIES} ${OpenCV_LIBRARIES} "${ONNXRUNTIME_ROOT}/runtimes/win-x64/native/onnxruntime.lib" Shell32)
file(GLOB TORCH_RUNTIME_DLLS "${TORCH_ROOT}/lib/*.dll")
add_custom_command(TARGET vsr-runner POST_BUILD
  COMMAND "${CMAKE_COMMAND}" -E copy_if_different ${TORCH_RUNTIME_DLLS} $<TARGET_FILE_DIR:vsr-runner>
  COMMAND "${CMAKE_COMMAND}" -E copy_if_different "${ONNXRUNTIME_ROOT}/runtimes/win-x64/native/onnxruntime.dll" $<TARGET_FILE_DIR:vsr-runner>
  COMMAND "${CMAKE_COMMAND}" -E copy_if_different "${FFMPEG_EXE}" $<TARGET_FILE_DIR:vsr-runner>)
target_link_libraries(vsr-runner-test PRIVATE Shell32)
if(MSVC)
  target_compile_options(vsr-runner-test PRIVATE /UNDEBUG)
endif()

enable_testing()
add_test(NAME vsr-runner-contract COMMAND vsr-runner-test)
if(WIN32)
  add_test(NAME vsr-runner-unicode-argv
    COMMAND "${CMAKE_COMMAND}" "-DEXE=$<TARGET_FILE:vsr-runner>" "-DWORK=${CMAKE_CURRENT_BINARY_DIR}/unicode-argv" -P "${CMAKE_CURRENT_SOURCE_DIR}/unicode_argv_test.cmake")
endif()
if(VSR_TEST_OCR_MODEL)
  add_test(NAME vsr-runner-no-subtitle
    COMMAND "${CMAKE_COMMAND}" "-DEXE=$<TARGET_FILE:vsr-runner>" "-DWORK=${CMAKE_CURRENT_BINARY_DIR}/no-subtitle" "-DTEST_MODEL=${VSR_TEST_OCR_MODEL}" -P "${CMAKE_CURRENT_SOURCE_DIR}/no_subtitle_test.cmake")
endif()
