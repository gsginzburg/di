package di

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

type embeddedDependency struct{ _ int } // non-zero size gives each instance its own address

type embeddedRequestDependency struct {
	_ Scope `di.scope:"request"`
}

type EmbeddedBase struct {
	Dependency *embeddedDependency `di.inject:""`
}

type EmbeddedRequestBase struct {
	Request *embeddedRequestDependency `di.inject:"request"`
}

// An injection error inside an embedded struct must fail startup, exactly as
// it does for the bean's own fields, instead of leaving the field nil.
func TestEmbeddedInjectionErrorsFailInitialization(t *testing.T) {
	for _, test := range []struct {
		name     string
		beanType reflect.Type
		expected string
	}{
		{"missing dependency", reflect.TypeFor[*struct{ EmbeddedBase }](), "no candidates found for the injection"},
		{"request-scoped dependency", reflect.TypeFor[*struct{ EmbeddedRequestBase }](), requestScopedBeansCantBeInjected},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer resetContainer()
			_, err := RegisterBean("request", reflect.TypeFor[*embeddedRequestDependency]())
			require.NoError(t, err)
			_, err = RegisterBean("bean", test.beanType)
			require.NoError(t, err)
			require.EqualError(t, InitializeContainer(), test.expected)
		})
	}
}

type embeddedUnexportedBase struct {
	Dependency *embeddedDependency `di.inject:""`
	dependency *embeddedDependency `di.inject:""`
}

// Embedding a struct of an unexported type makes the embedded field itself
// unexported. Injection must reach its fields instead of panicking in reflect.
func TestInjectionIntoEmbeddedStructOfUnexportedType(t *testing.T) {
	defer resetContainer()
	type bean struct{ embeddedUnexportedBase }
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*bean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	instance := GetInstance("bean").(*bean)
	dependency := GetInstance("dependency")
	require.Same(t, dependency, instance.Dependency)
	require.Same(t, dependency, instance.dependency)
}

type EmbeddedInvalidBase struct {
	Value string `di.inject:""`
}

type EmbeddedInvalidMapBase struct {
	Values map[int]*embeddedDependency `di.inject:""`
}

type EmbeddedNestedInvalidBase struct{ EmbeddedInvalidBase }

// RegisterBean must reject an unsupported di.inject field inside an embedded
// struct, as it does for the bean's own fields, and keep the previous bean.
func TestRegisterBeanRejectsUnsupportedEmbeddedFields(t *testing.T) {
	for _, beanType := range []reflect.Type{
		reflect.TypeFor[*struct{ EmbeddedInvalidBase }](),
		reflect.TypeFor[*struct{ EmbeddedInvalidMapBase }](),
		reflect.TypeFor[*struct{ EmbeddedNestedInvalidBase }](),
	} {
		t.Run(beanType.String(), func(t *testing.T) {
			defer resetContainer()
			original := new(string)
			_, err := RegisterBeanInstance("bean", original)
			require.NoError(t, err)
			overwritten, err := RegisterBean("bean", beanType)
			require.False(t, overwritten)
			require.EqualError(t, err, unsupportedDependencyType)
			require.NoError(t, InitializeContainer())
			require.Same(t, original, GetInstance("bean"))
		})
	}
}
