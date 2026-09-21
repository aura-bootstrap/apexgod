# Shared Windows packaging for the user and development clients.
# CSJ binaries live outside Git; packaged clients still read data/template_fusion.
get_filename_component(FUSION_REPO_ROOT "${CMAKE_CURRENT_LIST_DIR}/.." ABSOLUTE)
set(FUSION_METADATA_DIR "${FUSION_REPO_ROOT}/resources/template_fusion")

# Explicit -D wins over the environment, followed by the sibling asset directory.
# "none" ships a slim package without CSJ templates (README/manifest only).
if(NOT DEFINED FUSION_RESOURCE_DIR OR "${FUSION_RESOURCE_DIR}" STREQUAL "")
  if(DEFINED ENV{FENGSHEN_FUSION_RESOURCE_DIR} AND NOT "$ENV{FENGSHEN_FUSION_RESOURCE_DIR}" STREQUAL "")
    set(FUSION_RESOURCE_DIR "$ENV{FENGSHEN_FUSION_RESOURCE_DIR}")
  else()
    set(FUSION_RESOURCE_DIR "${FUSION_REPO_ROOT}/../fengshen-slicer-assets/template_fusion")
  endif()
endif()
if(NOT "${FUSION_RESOURCE_DIR}" STREQUAL "none")
file(TO_CMAKE_PATH "${FUSION_RESOURCE_DIR}" FUSION_RESOURCE_DIR)
get_filename_component(FUSION_RESOURCE_DIR "${FUSION_RESOURCE_DIR}" ABSOLUTE BASE_DIR "${FUSION_REPO_ROOT}")

foreach(FUSION_MODE IN ITEMS mode1 mode2)
  if(FUSION_MODE STREQUAL "mode1")
    set(FUSION_EXPECTED_COUNT 55)
  else()
    set(FUSION_EXPECTED_COUNT 94)
  endif()
  file(GLOB FUSION_TEMPLATES LIST_DIRECTORIES false "${FUSION_RESOURCE_DIR}/${FUSION_MODE}/*.csj")
  list(LENGTH FUSION_TEMPLATES FUSION_TEMPLATE_COUNT)
  if(NOT FUSION_TEMPLATE_COUNT EQUAL FUSION_EXPECTED_COUNT)
    message(FATAL_ERROR
      "Incomplete fusion resources: ${FUSION_RESOURCE_DIR}/${FUSION_MODE} "
      "(expected ${FUSION_EXPECTED_COUNT} CSJ files, found ${FUSION_TEMPLATE_COUNT}). "
      "Restore both template sets or set FENGSHEN_FUSION_RESOURCE_DIR to their parent directory.")
  endif()
  install(DIRECTORY "${FUSION_RESOURCE_DIR}/${FUSION_MODE}"
    DESTINATION "${INSTALL_BUNDLE_DATA_DIR}/template_fusion"
    COMPONENT Runtime FILES_MATCHING PATTERN "*.csj")
endforeach()
endif()
install(FILES "${FUSION_METADATA_DIR}/README.md" "${FUSION_METADATA_DIR}/manifest.json"
  DESTINATION "${INSTALL_BUNDLE_DATA_DIR}/template_fusion" COMPONENT Runtime)
