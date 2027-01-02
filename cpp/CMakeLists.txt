cmake_minimum_required(VERSION 3.20)
project(oxa VERSION 4.6.0 LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if(NOT CMAKE_BUILD_TYPE)
  set(CMAKE_BUILD_TYPE Debug)
endif()

if(MSVC)
  add_compile_options(/W4 /permissive-)
else()
  add_compile_options(-Wall -Wextra -Wpedantic -Werror)
endif()

option(OXA_COVERAGE "Instrument targets for gcov/lcov coverage" OFF)
if(OXA_COVERAGE)
  add_compile_options(--coverage)
  add_link_options(--coverage)
endif()

add_library(oxa
  src/json.cpp
  src/ir.cpp
  src/signature.cpp
  src/terminal.cpp
  src/citation.cpp
  src/schema_dialect.cpp
  src/tool_change.cpp
  src/native.cpp
  src/modelmap.cpp
  src/sse.cpp
  src/openai/chatcompletions.cpp
  src/openai/codex.cpp
  src/openai/responses.cpp
  src/anthropic/messages.cpp
  src/systemone/jev.cpp
  src/google/gemini.cpp
  src/google/gemini_citations.cpp
  src/google/gemini_encode.cpp
  src/google/gemini_stream.cpp
  src/google/interactions.cpp
  src/google/interactions_stream.cpp
)
target_compile_features(oxa PUBLIC cxx_std_20)
target_include_directories(oxa PUBLIC
  $<BUILD_INTERFACE:${CMAKE_CURRENT_SOURCE_DIR}/include>
  $<INSTALL_INTERFACE:${CMAKE_INSTALL_INCLUDEDIR}>
)

add_library(oxa_vectest src/vectest.cpp)
target_include_directories(oxa_vectest PUBLIC ${CMAKE_CURRENT_SOURCE_DIR}/include)
target_link_libraries(oxa_vectest PUBLIC oxa)

add_executable(oxa_bench benchmarks/bench.cpp)
target_link_libraries(oxa_bench PRIVATE oxa)

include(GNUInstallDirs)
include(CMakePackageConfigHelpers)

install(TARGETS oxa
  EXPORT oxaTargets
  ARCHIVE DESTINATION ${CMAKE_INSTALL_LIBDIR}
  LIBRARY DESTINATION ${CMAKE_INSTALL_LIBDIR}
  RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR}
  INCLUDES DESTINATION ${CMAKE_INSTALL_INCLUDEDIR}
)

install(DIRECTORY include/oxa DESTINATION ${CMAKE_INSTALL_INCLUDEDIR})

install(EXPORT oxaTargets
  FILE oxaTargets.cmake
  NAMESPACE oxa::
  DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/oxa
)

write_basic_package_version_file(
  ${CMAKE_CURRENT_BINARY_DIR}/oxaConfigVersion.cmake
  VERSION ${PROJECT_VERSION}
  COMPATIBILITY SameMajorVersion
)

configure_package_config_file(
  ${CMAKE_CURRENT_SOURCE_DIR}/cmake/oxaConfig.cmake.in
  ${CMAKE_CURRENT_BINARY_DIR}/oxaConfig.cmake
  INSTALL_DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/oxa
)

install(FILES
  ${CMAKE_CURRENT_BINARY_DIR}/oxaConfig.cmake
  ${CMAKE_CURRENT_BINARY_DIR}/oxaConfigVersion.cmake
  DESTINATION ${CMAKE_INSTALL_LIBDIR}/cmake/oxa
)

enable_testing()

foreach(t test_codex test_tool_change test_loss_details test_status test_json test_ir test_modelmap test_sse test_chatcompletions test_anthropic test_responses test_jev test_gemini test_interactions test_vectors test_stream test_stream_corpus test_constants test_rawjson test_native_request test_native_tools test_fidelity_v2411 test_terminal_ir test_terminal_responses test_terminal_interactions test_terminal_chatcompletions test_terminal_anthropic test_terminal_gemini test_terminal_cross test_signature_ir test_signature_gemini test_signature_anthropic test_signature_chatcompletions test_signature_interactions test_signature_fixtures test_grounding_citations)
  add_executable(${t} tests/${t}.cpp)
  target_link_libraries(${t} PRIVATE oxa oxa_vectest)
  add_test(NAME ${t} COMMAND ${t})
  set_tests_properties(${t} PROPERTIES WORKING_DIRECTORY ${CMAKE_CURRENT_SOURCE_DIR})
endforeach()
